// Opens N WebSockets to examples/pulse and counts the samples that arrive:
//   pulseload PORT VIEWERS SECONDS
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

static double now(void) {
  struct timespec t;
  clock_gettime(CLOCK_MONOTONIC, &t);
  return (double)t.tv_sec + (double)t.tv_nsec / 1e9;
}

int main(int argc, char** argv) {
  if (argc < 4) return 2;
  const int n = atoi(argv[2]);
  struct rlimit l;
  getrlimit(RLIMIT_NOFILE, &l);
  l.rlim_cur = (rlim_t)n + 64;
  if (setrlimit(RLIMIT_NOFILE, &l) != 0) perror("setrlimit");
  struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons((unsigned short)atoi(argv[1]))};
  a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  struct pollfd* p = calloc((size_t)n, sizeof *p);
  const char* ask =
      "GET /live HTTP/1.1\r\nHost: a\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
      "Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n";
  for (int i = 0; i < n; i++) {
    p[i].fd = socket(AF_INET, SOCK_STREAM, 0);
    p[i].events = POLLIN;
    int tries = 0;
    while (connect(p[i].fd, (struct sockaddr*)&a, sizeof a) != 0) {
      if (errno == EINTR) continue;
      if (++tries > 100) return perror("connect"), 1;
      close(p[i].fd);
      usleep(10000);
      p[i].fd = socket(AF_INET, SOCK_STREAM, 0);
    }
    if (write(p[i].fd, ask, strlen(ask)) < 0) return perror("write"), 1;
    fcntl(p[i].fd, F_SETFL, O_NONBLOCK);
  }
  static char buf[1 << 16];
  const double start = now() + 2;  // the last minute comes first
  const double end = start + atof(argv[3]);
  long samples = 0, bytes = 0, gone = 0;
  while (now() < end) {
    if (poll(p, (nfds_t)n, 100) <= 0) continue;
    const int counts = now() >= start;
    for (int i = 0; i < n; i++) {
      if (!p[i].revents) continue;
      const long k = read(p[i].fd, buf, sizeof buf);
      if (k <= 0) {
        if (k < 0 && errno == EAGAIN) continue;
        gone++;
        p[i].fd = -1;
        continue;
      }
      if (!counts) continue;
      bytes += k;
      // Every sample has one "t".
      for (long j = 0; j + 3 < k; j++) samples += buf[j] == '"' && buf[j + 1] == 't' && buf[j + 2] == '"';
    }
  }
  printf("%d viewers: %.0f samples/s, %.0f MB/s, %ld lost\n", n, (double)samples / atof(argv[3]), (double)bytes / atof(argv[3]) / 1e6, gone);
}
