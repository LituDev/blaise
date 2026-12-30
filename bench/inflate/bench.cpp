// Unpacks each file given, packed by libdeflate at level 6, with libdeflate
// and with std.compress.flate, and checks the results. The output's memory is there
// before for both. Then the same with all the files one after the other in
// each round: a file that is unpacked over and over is one whose branches the
// processor has learnt, which few programs have. With COUNT=1, what the processor counted for each 1000
// bytes of output instead of the speed: instructions and cycles, and as root
// its wrong guesses of branches and more.
#include <libdeflate.h>

#include <cmath>
#include <cstring>
#include <string>
#include <vector>

#include "../libs/bench.hpp"
#include "counters.hpp"
#include "port.cpp"

using Out = bz::Vec<std::uint8_t>;

static std::vector<unsigned char> load(const char* path) {
  std::vector<unsigned char> in(3000000);
  std::FILE* f = std::fopen(path, "rb");
  if (f == nullptr) bench::die(path);
  in.resize(std::fread(in.data(), 1, in.size(), f));
  std::fclose(f);
  return in;
}

template <class F>
static void count(const char* who, const char* file, double bytes, F f) {
  counters::Sample best{};
  for (int r = 0; r < bench::rounds() * 3; r++) {
    const auto a = counters::now();
    f();
    const auto b = counters::now();
    if (r == 0 || b.v[0] - a.v[0] < best.v[0])
      for (int i = 0; i < counters::count; i++) best.v[i] = b.v[i] - a.v[i];
  }
  std::printf("%-18s %-10s", file, who);
  for (int i = 0; i < counters::shown(); i++) std::printf(" %9.2f", best.v[i] * 1000 / bytes);
  std::printf("\n");
}

struct File {
  std::string name;
  std::vector<unsigned char> in, z, o;
  Out w;
  double best[2] = {1e9, 1e9};
};

static void in_turn(int argc, char** argv, libdeflate_compressor* c, libdeflate_decompressor* d) {
  std::vector<File> files(argc - 1);
  for (int a = 1; a < argc; a++) {
    File& f = files[a - 1];
    f.name = argv[a];
    f.name = f.name.substr(f.name.rfind('/') + 1);
    f.in = load(argv[a]);
    f.z.resize(f.in.size() + 100000);
    f.o.resize(f.in.size());
    f.z.resize(libdeflate_deflate_compress(c, f.in.data(), f.in.size(), f.z.data(), f.z.size()));
    if (!m_port::f_unpack(bz::Slice<std::uint8_t>{f.z.data(), f.z.size()}, f.w).ok()) bench::die("std.compress.flate");
  }
  for (int r = 0; r < bench::rounds() * 4; r++) {
    for (int who = 0; who < 2; who++) {
      for (File& f : files) {
        const double t = bench::now();
        if (who == 0) {
          std::size_t n = 0;
          libdeflate_deflate_decompress(d, f.z.data(), f.z.size(), f.o.data(), f.o.size(), &n);
        } else {
          f.w.len = 0;
          if (!m_port::f_unpack(bz::Slice<std::uint8_t>{f.z.data(), f.z.size()}, f.w).ok()) bench::die("std.compress.flate");
        }
        f.best[who] = std::min(f.best[who], bench::now() - t);
      }
    }
  }
  std::printf("in turn\n");
  double sum = 0;
  double all[2] = {0, 0};
  for (const File& f : files) {
    const double mb = double(f.in.size()) / 1e6;
    std::printf("%-18s %5.1fx %8.0f %8.0f MB/s %6.2f\n", f.name.c_str(), double(f.in.size()) / double(f.z.size()),
                mb / f.best[0], mb / f.best[1], f.best[0] / f.best[1]);
    sum += std::log(f.best[0] / f.best[1]);
    all[0] += f.best[0];
    all[1] += f.best[1];
  }
  std::printf("mean %.3f, all of them in %.2f ms and %.2f ms: %.3f\n", std::exp(sum / double(files.size())),
              all[0] * 1e3, all[1] * 1e3, all[0] / all[1]);
}

int main(int argc, char** argv) {
  auto* c = libdeflate_alloc_compressor(6);
  auto* d = libdeflate_alloc_decompressor();
  const bool counting = std::getenv("COUNT") != nullptr;
  if (counting) {
    counters::open();
    std::printf("%-18s %-10s", "per 1000 bytes", "");
    for (int i = 0; i < counters::shown(); i++) std::printf(" %9s", counters::titles[i]);
    std::printf("\n");
  }
  double sum = 0;
  for (int a = 1; a < argc; a++) {
    const auto in = load(argv[a]);
    std::vector<unsigned char> z(in.size() + 100000), o(in.size());
    const std::size_t zn = libdeflate_deflate_compress(c, in.data(), in.size(), z.data(), z.size());
    const bz::Slice<std::uint8_t> xs{z.data(), zn};
    Out w;
    if (!m_port::f_unpack(xs, w).ok() || w.len != in.size() || std::memcmp(w.data, in.data(), in.size()) != 0)
      bench::die("std.compress.flate gives something else");
    const auto theirs = [&] {
      std::size_t n = 0;
      if (libdeflate_deflate_decompress(d, z.data(), zn, o.data(), o.size(), &n) != LIBDEFLATE_SUCCESS)
        bench::die("libdeflate");
    };
    const auto ours = [&] {
      w.len = 0;
      if (!m_port::f_unpack(xs, w).ok()) bench::die("std.compress.flate");
    };
    const std::string path = argv[a];
    const std::string file = path.substr(path.rfind('/') + 1);
    if (counting) {
      count("libdeflate", file.c_str(), double(in.size()), theirs);
      count("blaise", "", double(in.size()), ours);
      continue;
    }
    const int times = std::max<int>(1, 3000000 / int(in.size()));
    double best[2] = {1e9, 1e9};
    for (int r = 0; r < bench::rounds() * 2; r++) {
      double t = bench::now();
      for (int i = 0; i < times; i++) theirs();
      best[0] = std::min(best[0], bench::now() - t);
      t = bench::now();
      for (int i = 0; i < times; i++) ours();
      best[1] = std::min(best[1], bench::now() - t);
    }
    const double mb = double(in.size()) * times / 1e6;
    std::printf("%-18s %5.1fx %8.0f %8.0f MB/s %6.2f\n", file.c_str(), double(in.size()) / double(zn), mb / best[0],
                mb / best[1], best[0] / best[1]);
    sum += std::log(best[0] / best[1]);
  }
  if (counting) return 0;
  std::printf("mean %.3f\n", std::exp(sum / (argc - 1)));
  in_turn(argc, argv, c, d);
}
