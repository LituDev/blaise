// A client that keeps a Redis server busy, for bench/apps/run.sh:
// kvload PORT CONNECTIONS PIPELINE SECONDS. Half SET and half GET of 100,000
// keys with values of 32 bytes; one thread, as redis-benchmark.
#include <arpa/inet.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

static double now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return (double)t.tv_sec + (double)t.tv_nsec / 1e9; }
static uint64_t seed = 88172645463325252ull;
static uint64_t rnd(void) { seed ^= seed << 13; seed ^= seed >> 7; seed ^= seed << 17; return seed; }

int main(int argc, char **argv) {
  int port = atoi(argv[1]), n = atoi(argv[2]), p = atoi(argv[3]);
  double secs = atof(argv[4]);
  if (argc < 5 || n > 512 || p > 256) return 1;
  static struct pollfd fds[512];
  static int left[512];   // answers to come
  static int skip[512];   // lines of an answer to come
  for (int i = 0; i < n; i++) {
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons((uint16_t)port), .sin_addr.s_addr = htonl(INADDR_LOOPBACK)};
    fds[i].fd = socket(AF_INET, SOCK_STREAM, 0);
    fds[i].events = POLLIN;
    int one = 1;
    if (connect(fds[i].fd, (struct sockaddr *)&a, sizeof a)) { perror("connect"); return 1; }
    setsockopt(fds[i].fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
  }
  static char out[65536], in[262144];
  uint64_t done = 0;
  double start = now(), t = start;
  for (int first = 1; t - start < secs; first = 0) {
    if (!first) poll(fds, (nfds_t)n, 1000);
    for (int i = 0; i < n; i++) {
      if (!first) {
        if (!(fds[i].revents & POLLIN)) continue;
        ssize_t got = read(fds[i].fd, in, sizeof in);
        if (got <= 0) { fprintf(stderr, "closed\n"); return 1; }
        for (char *c = in, *e = in + got; (c = memchr(c, '\n', (size_t)(e - c))) != 0; c++) {
          // "+OK", or "$32" and then a line, or "$-1".
          if (skip[i] < 0) { skip[i] = 0; left[i]--; done++; continue; }
          char *l = c;
          while (l > in && l[-1] != '\n') l--;
          if (*l == '-') { fprintf(stderr, "refused\n"); return 1; }
          if (*l == '$' ? l[1] != '-' : *l != '+') { skip[i] = -1; continue; }
          left[i]--;
          done++;
        }
        if (left[i] > 0) continue;
      }
      int len = 0;
      for (int k = 0; k < p; k++) {
        unsigned key = (unsigned)(rnd() % 100000);
        if (rnd() & 1) len += sprintf(out + len, "*3\r\n$3\r\nSET\r\n$10\r\nkey:%06u\r\n$32\r\n%032u\r\n", key, key);
        else len += sprintf(out + len, "*2\r\n$3\r\nGET\r\n$10\r\nkey:%06u\r\n", key);
      }
      if (write(fds[i].fd, out, (size_t)len) != len) { fprintf(stderr, "short\n"); return 1; }
      left[i] = p;
    }
    t = now();
  }
  printf("  %d connections, %d at once on each: %.0f answers/s\n", n, p, (double)done / (t - start));
}
