// Asks a DNS server as fast as it answers, for bench/apps/run.sh: dnsload PORT
// WINDOW SECONDS. WINDOW questions are on their way at once. With PORT 0 it is a
// server instead, on port WINDOW, that sends every packet back: the most that
// any server on one thread can do here.
#include <arpa/inet.h>
#include <poll.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

static double now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return (double)t.tv_sec + (double)t.tv_nsec / 1e9; }

int main(int argc, char **argv) {
  if (argc < 4) return 1;
  int port = atoi(argv[1]), window = atoi(argv[2]), s = socket(AF_INET, SOCK_DGRAM, 0);
  struct sockaddr_in a = {.sin_family = AF_INET, .sin_addr.s_addr = htonl(INADDR_LOOPBACK)};
  static unsigned char b[65536];
  if (port == 0) {
    a.sin_port = htons((unsigned short)window);
    if (bind(s, (struct sockaddr *)&a, sizeof a)) return 1;
    for (;;) {
      struct sockaddr_in from;
      socklen_t n = sizeof from;
      struct pollfd p = {s, POLLIN, 0};
      poll(&p, 1, -1);
      ssize_t got = recvfrom(s, b, sizeof b, 0, (struct sockaddr *)&from, &n);
      if (got > 0) sendto(s, b, (size_t)got, 0, (struct sockaddr *)&from, n);
    }
  }
  a.sin_port = htons((unsigned short)port);
  if (connect(s, (struct sockaddr *)&a, sizeof a)) return 1;
  const char *names[4] = {"\7example\4test", "\3www\7example\4test", "\1x\4apps\7example\4test", "\2no\7example\4test"};
  unsigned char q[4][64];
  size_t len[4];
  for (int i = 0; i < 4; i++) {
    size_t n = strlen(names[i]) + 1;
    memcpy(q[i], "\0\0\1\0\0\1\0\0\0\0\0\0", 12);
    memcpy(q[i] + 12, names[i], n);
    memcpy(q[i] + 12 + n, "\0\1\0\1", 4);
    len[i] = 16 + n;
  }
  double secs = atof(argv[3]), start = now();
  long done = 0, lost = 0, sent = 0;
  int out = 0;
  while (now() - start < secs) {
    for (; out < window; out++, sent++) send(s, q[sent & 3], len[sent & 3], 0);
    struct pollfd p = {s, POLLIN, 0};
    if (poll(&p, 1, 50) == 0) { lost += out; out = 0; continue; }
    while (out > 0 && recv(s, b, sizeof b, MSG_DONTWAIT) > 0) { out--; done++; }
  }
  printf("  %.0f answers/s, %ld lost\n", (double)done / (now() - start), lost);
}
