// The billion row challenge in C, for bench/apps/run.sh: the file mapped, a
// thread for each part, words compared eight bytes at a time, a hash table for
// each thread.
#include <fcntl.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>

typedef struct { const char *name; uint32_t len; int32_t min, max; int64_t sum; uint64_t count, hash; } Row;
typedef struct { const char *from, *to; Row rows[32768]; } Part;

static uint64_t load(const char *p) { uint64_t x; memcpy(&x, p, 8); return x; }
static uint64_t semi(uint64_t w) {
  uint64_t x = w ^ 0x3B3B3B3B3B3B3B3Bull;
  return (x - 0x0101010101010101ull) & ~x & 0x8080808080808080ull;
}
static Row *find(Row *rows, const char *s, uint32_t len, uint64_t h) {
  uint32_t i = h >> 49;
  while (rows[i].len && (rows[i].hash != h || rows[i].len != len || memcmp(rows[i].name, s, len))) i = (i + 1) & 32767;
  Row *r = &rows[i];
  if (!r->len) *r = (Row){s, len, 999, -999, 0, 0, h};
  return r;
}
static void *work(void *arg) {
  Part *t = arg;
  const char *p = t->from;
  while (p < t->to) {
    const char *s = p;
    uint64_t h = 0, w = load(p), m;
    while (!(m = semi(w))) { h = (h ^ w) * 0x9E3779B97F4A7C15ull; h ^= h >> 29; p += 8; w = load(p); }
    h = (h ^ (w & ((m ^ (m - 1)) >> 8))) * 0x9E3779B97F4A7C15ull;
    p += __builtin_ctzll(m) / 8;
    Row *r = find(t->rows, s, (uint32_t)(p - s), h);
    p++;
    int neg = *p == '-';
    p += neg;
    int n = p[1] == '.' ? (p[0] - '0') * 10 + p[2] - '0' : (p[0] - '0') * 100 + (p[1] - '0') * 10 + p[3] - '0';
    p += p[1] == '.' ? 4 : 5;
    n = neg ? -n : n;
    if (n < r->min) r->min = n;
    if (n > r->max) r->max = n;
    r->sum += n;
    r->count++;
  }
  return 0;
}
static int order(const void *a, const void *b) {
  const Row *x = a, *y = b;
  int c = memcmp(x->name, y->name, x->len < y->len ? x->len : y->len);
  return c ? c : (int)x->len - (int)y->len;
}
int main(int argc, char **argv) {
  int n = argc > 2 ? atoi(argv[2]) : 8, fd = open(argv[1], O_RDONLY);
  struct stat st;
  fstat(fd, &st);
  const char *base = mmap(0, (size_t)st.st_size + 16384, PROT_READ, MAP_PRIVATE, fd, 0), *end = base + st.st_size, *at = base;
  Part *parts = calloc((size_t)n, sizeof(Part));
  pthread_t ids[64];
  for (int i = 0; i < n; i++) {
    parts[i].from = at;
    at = i + 1 == n ? end : (const char *)memchr(base + st.st_size / n * (i + 1), '\n', 1000) + 1;
    parts[i].to = at;
    pthread_create(&ids[i], 0, work, &parts[i]);
  }
  static Row all[32768];
  for (int i = 0; i < n; i++) {
    pthread_join(ids[i], 0);
    for (int k = 0; k < 32768; k++) {
      Row *r = &parts[i].rows[k];
      if (!r->len) continue;
      Row *a = find(all, r->name, r->len, r->hash);
      if (r->min < a->min) a->min = r->min;
      if (r->max > a->max) a->max = r->max;
      a->sum += r->sum;
      a->count += r->count;
    }
  }
  int c = 0;
  for (int k = 0; k < 32768; k++) if (all[k].len) all[c++] = all[k];
  qsort(all, (size_t)c, sizeof(Row), order);
  for (int k = 0; k < c; k++)
    printf("%.*s=%.1f/%.1f/%.1f\n", (int)all[k].len, all[k].name, all[k].min / 10.0, (double)all[k].sum / (double)all[k].count / 10.0, all[k].max / 10.0);
}
