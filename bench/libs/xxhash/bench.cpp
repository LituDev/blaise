// Cyan4973/xxHash (XXH32 and XXH64) against the Blaise port in
// examples/xxhash.
#define XXH_STATIC_LINKING_ONLY
#define XXH_IMPLEMENTATION
#include "xxhash.h"

#include <cstring>
#include <string>

#include "../bench.hpp"
#include "bzxxhash.cpp"

namespace x = m_hash__xx;
using Vec = bz::Vec<std::uint8_t>;

int main() {
  bench::Random r{99};
  const std::size_t big = 1 << 20;
  Vec data;
  if (!data.reserve(big)) bench::die("memory");
  for (std::size_t i = 0; i < big; i++) data.data[i] = static_cast<std::uint8_t>(r.next());
  int checked = 0;
  for (std::size_t n = 0; n < 70000; n = n < 600 ? n + 1 : n + 997) {
    data.len = n;
    const std::uint32_t s = r.next();
    const std::uint64_t t = (std::uint64_t{r.next()} << 32) | r.next();
    if (XXH32(data.data, n, s) != x::f_hash32(data, s)) bench::die("XXH32 differs");
    if (XXH64(data.data, n, t) != x::f_hash64(data, t)) bench::die("XXH64 differs");
    checked++;
  }
  std::printf("same hashes for %d lengths\n", checked);
  for (const std::size_t n : {std::size_t{8}, std::size_t{37}, std::size_t{256}, big}) {
    data.len = n;
    const int reps = static_cast<int>(std::max<std::size_t>(1, (4 << 20) / (n + 32)));
    const std::string size = n == big ? "1 MiB" : std::to_string(n) + " B";
    const double mb = double(n) * reps;
    // Each hash seeds the next: the time is that of one after the other.
    bench::compare(("XXH32 of " + size).c_str(), mb, "MB/s",
        [&] { std::uint32_t h = 0; for (int i = 0; i < reps; i++) h = XXH32(data.data, n, h); bench::keep(h); },
        [&] { std::uint32_t h = 0; for (int i = 0; i < reps; i++) h = x::f_hash32(data, h); bench::keep(h); });
    bench::compare(("XXH64 of " + size).c_str(), mb, "MB/s",
        [&] { std::uint64_t h = 0; for (int i = 0; i < reps; i++) h = XXH64(data.data, n, h); bench::keep(h); },
        [&] { std::uint64_t h = 0; for (int i = 0; i < reps; i++) h = x::f_hash64(data, h); bench::keep(h); });
  }
}
