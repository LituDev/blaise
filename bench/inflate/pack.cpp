// Packs each file given with std.compress.flate and with libdeflate at every level
// up to 9. No two pack alike, so the speeds compare at the same size: that of
// the two levels on either side of std.compress.flate's, in proportion.
#include <libdeflate.h>

#include <cmath>
#include <cstring>
#include <string>
#include <vector>

#include "../libs/bench.hpp"
#include "port.cpp"

int main(int argc, char** argv) {
  double sum = 0;
  double all[2] = {0, 0};
  for (int a = 1; a < argc; a++) {
    std::vector<unsigned char> in(3000000);
    std::FILE* f = std::fopen(argv[a], "rb");
    if (f == nullptr) bench::die(argv[a]);
    in.resize(std::fread(in.data(), 1, in.size(), f));
    std::fclose(f);
    const bz::Slice<std::uint8_t> xs{in.data(), in.size()};
    bz::Vec<std::uint8_t> w;
    if (!m_port::f_pack(xs, w).ok()) bench::die("std.compress.flate");
    std::vector<unsigned char> z(in.size() + 100000), back(in.size());
    std::size_t got = 0;
    auto* d = libdeflate_alloc_decompressor();
    if (libdeflate_deflate_decompress(d, w.data, w.len, back.data(), back.size(), &got) != LIBDEFLATE_SUCCESS ||
        got != in.size() || std::memcmp(back.data(), in.data(), got) != 0)
      bench::die("std.compress.flate gives something else");
    const int times = std::max<int>(1, 1000000 / int(in.size()));
    double best[10];
    std::size_t size[10];
    for (int l = 0; l <= 9; l++) best[l] = 1e9;
    libdeflate_compressor* c[10];
    for (int l = 1; l <= 9; l++) c[l] = libdeflate_alloc_compressor(l);
    for (int r = 0; r < bench::rounds(); r++) {
      for (int l = 0; l <= 9; l++) {
        const double t = bench::now();
        for (int i = 0; i < times; i++) {
          if (l == 0) {
            w.len = 0;
            if (!m_port::f_pack(xs, w).ok()) bench::die("std.compress.flate");
          } else {
            size[l] = libdeflate_deflate_compress(c[l], in.data(), in.size(), z.data(), z.size());
          }
        }
        best[l] = std::min(best[l], (bench::now() - t) / times);
      }
    }
    size[0] = w.len;
    int l = 1;
    while (l < 8 && size[l + 1] > size[0]) l++;
    // Between level l and the next; outside both, the nearer.
    double part = size[l] == size[l + 1] ? 0 : (double(size[l]) - double(size[0])) / (double(size[l]) - double(size[l + 1]));
    part = std::min(1.0, std::max(0.0, part));
    const double theirs = std::exp((1 - part) * std::log(best[l]) + part * std::log(best[l + 1]));
    const std::string path = argv[a];
    std::printf("%-18s blaise %8zu bytes %5.0f MB/s, as level %.1f", path.substr(path.rfind('/') + 1).c_str(), size[0],
                double(in.size()) / best[0] / 1e6, l + part);
    std::printf(" at %5.0f MB/s: %.2f   level 6 %8zu bytes %5.0f MB/s\n", double(in.size()) / theirs / 1e6, theirs / best[0],
                size[6], double(in.size()) / best[6] / 1e6);
    sum += std::log(theirs / best[0]);
    all[0] += theirs;
    all[1] += best[0];
  }
  std::printf("mean %.3f, all of them in %.1f ms and %.1f ms: %.3f\n", std::exp(sum / (argc - 1)), all[0] * 1e3,
              all[1] * 1e3, all[0] / all[1]);
}
