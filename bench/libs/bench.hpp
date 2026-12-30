// What the drivers of bench/libs share: timing two implementations of the
// same work in turn, and saying how they compare.
#pragma once

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <vector>

#ifdef __APPLE__
#include <libproc.h>
#include <unistd.h>
#endif

namespace bench {

inline double now() {
  return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
}

[[noreturn]] inline void die(const char* what) {
  std::fprintf(stderr, "FAILED: %s\n", what);
  std::exit(1);
}

// Keeps the compiler from dropping work whose result is not otherwise used.
template <class T>
inline void keep(const T& v) {
  asm volatile("" : : "g"(&v) : "memory");
}

inline int rounds() {
  const char* r = std::getenv("ROUNDS");
  return r != nullptr ? std::max(1, std::atoi(r)) : 15;
}

inline double median(std::vector<double> v) {
  std::sort(v.begin(), v.end());
  return v[v.size() / 2];
}

// The instructions this process has run so far, which macOS keeps count of;
// 0 elsewhere.
inline double instructions() {
#ifdef __APPLE__
  rusage_info_v4 u{};
  if (proc_pid_rusage(getpid(), RUSAGE_INFO_V4, reinterpret_cast<rusage_info_t*>(&u)) == 0)
    return static_cast<double>(u.ri_instructions);
#endif
  return 0;
}

// With COUNT=1 the columns are instructions for each unit, and the last one the
// port's over the original's: below 1, the port runs fewer.
template <class A, class B>
void count(const char* what, double units, A&& a, B&& b) {
  std::vector<double> na, nb;
  a();
  b();
  for (int r = 0; r < rounds(); r++) {
    const double t0 = instructions();
    a();
    const double t1 = instructions();
    b();
    na.push_back(t1 - t0);
    nb.push_back(instructions() - t1);
  }
  const double ma = median(na), mb = median(nb);
  std::printf("%-34s %10.2f %10.2f each      %6.2f\n", what, ma / units, mb / units, mb / ma);
}

// Times one call of a (the original) and of b (the port), in turn and
// swapping which goes first, and prints the medians as `units` per second.
// Each should take a few milliseconds. The last column is the port's speed
// over the original's: above 1, the port is faster.
template <class A, class B>
void compare(const char* what, double units, const char* unit, A&& a, B&& b) {
  if (std::getenv("COUNT") != nullptr) return count(what, units, a, b);
  std::vector<double> ta, tb;
  a();
  b();
  for (int r = 0; r < rounds(); r++) {
    for (int k = 0; k < 2; k++) {
      const bool first = (r + k) % 2 == 0;
      const double t = now();
      if (first) a(); else b();
      (first ? ta : tb).push_back(now() - t);
    }
  }
  const double ma = median(ta), mb = median(tb);
  std::printf("%-34s %10.1f %10.1f %-9s %6.2f\n", what, units / ma / 1e6, units / mb / 1e6, unit, ma / mb);
}

struct Random {
  std::uint64_t s;
  std::uint32_t next() {
    s ^= s << 13;
    s ^= s >> 7;
    s ^= s << 17;
    return static_cast<std::uint32_t>(s >> 16);
  }
};

}  // namespace bench
