// Random data packed by std.compress.flate, which zlib must give back. Then the same
// packed by libdeflate at every level, two times in three damaged, unpacked by std.compress.flate and by zlib: both must refuse it, or both
// give the same. Built with the sanitizers and every runtime test kept.
//   fuzz SEED SECONDS TEXT-FILE
#include <libdeflate.h>
#include <zlib.h>

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <random>
#include <vector>

#include "port.cpp"

using Data = std::vector<unsigned char>;
static std::mt19937_64 rng;
static std::size_t below(std::size_t n) { return rng() % n; }

static Data make(const Data& text) {
  Data in(below(below(4) != 0 ? 3000 : 200000));
  const std::size_t kind = below(5);
  const std::size_t from = below(text.size());
  std::size_t back = 1 + below(40);
  for (std::size_t i = 0; i < in.size(); i++) {
    const auto any = static_cast<unsigned char>(rng());
    switch (kind) {
      case 0: in[i] = text[(from + i) % text.size()]; break;
      case 1: in[i] = any; break;
      case 2: in[i] = i >= back ? in[i - back] : any; break;
      case 3: in[i] = below(8) != 0 ? static_cast<unsigned char>('a' + below(6)) : any; break;
      default:
        if (below(50) == 0) back = 1 + below(i + 1 < 300 ? i + 1 : 300);
        in[i] = i >= back && below(50) != 0 ? in[i - back] : any;
    }
  }
  return in;
}

static bool by_zlib(const Data& z, std::size_t n, Data& out, std::size_t& got) {
  z_stream s{};
  inflateInit2(&s, -15);
  s.next_in = const_cast<Bytef*>(z.data());
  s.avail_in = static_cast<uInt>(n);
  s.next_out = out.data();
  s.avail_out = static_cast<uInt>(out.size());
  const int r = inflate(&s, Z_FINISH);
  got = s.total_out;
  inflateEnd(&s);
  return r == Z_STREAM_END;
}

int main(int argc, char** argv) {
  if (argc != 4) return 2;
  rng.seed(std::strtoull(argv[1], nullptr, 10));
  Data text(200000);
  std::FILE* f = std::fopen(argv[3], "rb");
  if (f == nullptr) return 2;
  text.resize(std::fread(text.data(), 1, text.size(), f));
  std::fclose(f);
  libdeflate_compressor* c[13];
  for (int i = 0; i < 13; i++) c[i] = libdeflate_alloc_compressor(i);
  long streams = 0, good = 0;
  Data out(4000000);
  for (const std::time_t end = std::time(nullptr) + std::atoi(argv[2]); std::time(nullptr) < end; streams++) {
    const Data in = make(text);
    {
      bz::Vec<std::uint8_t> w;
      if (!m_port::f_pack(bz::Slice<std::uint8_t>{in.data(), in.size()}, w).ok()) return 3;
      Data packed(w.data, w.data + w.len);
      std::size_t n = 0;
      if (!by_zlib(packed, packed.size(), out, n) || n != in.size() || std::memcmp(out.data(), in.data(), n) != 0) {
        std::printf("std.compress.flate: zlib gives something else, seed %s stream %ld\n", argv[1], streams);
        return 1;
      }
    }
    Data z(in.size() + 5000);
    std::size_t n = libdeflate_deflate_compress(c[below(13)], in.data(), in.size(), z.data(), z.size());
    for (std::size_t k = below(3) != 0 ? 1 + below(3) : 0; k > 0; k--) {
      const std::size_t what = below(3);
      if (what == 0) z[below(n)] ^= static_cast<unsigned char>(1U << below(8));
      if (what == 1) z[below(n)] = static_cast<unsigned char>(rng());
      if (what == 2) n = 1 + below(n);
    }
    Data exact(z.begin(), z.begin() + static_cast<long>(n));  // so that reading past it is seen
    std::size_t want = 0;
    const bool ok = by_zlib(exact, n, out, want);
    if (!ok && want == out.size()) continue;
    bz::Vec<std::uint8_t> got;
    const bool ours = m_port::f_unpack(bz::Slice<std::uint8_t>{exact.data(), n}, got).ok();
    if (ok != ours || (ok && (got.len != want || (want != 0 && std::memcmp(got.data, out.data(), want) != 0)))) {
      std::printf("DIFFERENT: stream %ld, zlib %d, ours %d\n", streams, ok, ours);
      return 1;
    }
    good += ok ? 1 : 0;
  }
  std::printf("%ld streams, %ld good, the rest refused by both\n", streams, good);
}
