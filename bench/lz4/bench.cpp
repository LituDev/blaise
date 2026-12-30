// Benchmark: the reference LZ4 (liblz4: LZ4_compress_default and
// LZ4_decompress_safe) against the Blaise port in examples/lz4, on a corpus
// file cut into 64 KiB blocks. Built by bench/lz4/run.sh.
//
// It first checks the two interoperate: every block Blaise compresses must
// decompress with liblz4 to the input, and every block liblz4 compresses must
// decompress with Blaise to the input. Then it times each implementation's
// compression and decompression over the whole corpus, alternating the two
// ROUNDS times, and prints the median throughput of each and the compressed
// size each produced.

#include <lz4.h>

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

#include "lz4.cpp"

namespace b = m_lz4__block;
using In = bz::List<std::uint8_t, 65536>;
using Packed = bz::List<std::uint8_t, 65809>;

namespace {

struct Block {
  In raw;              // the input
  Packed blaise;       // compressed by Blaise
  std::vector<char> ref;  // compressed by liblz4
};

double now_s() {
  return std::chrono::duration<double>(std::chrono::steady_clock::now().time_since_epoch()).count();
}

double median(std::vector<double> v) {
  std::sort(v.begin(), v.end());
  return v[v.size() / 2];
}

[[noreturn]] void die(const char* what, std::size_t block) {
  std::fprintf(stderr, "block %zu: %s\n", block, what);
  std::exit(1);
}

}  // namespace

int main(int argc, char** argv) {
  if (argc < 2) {
    std::fprintf(stderr, "usage: bench CORPUS [ROUNDS]\n");
    return 2;
  }
  const int rounds = argc > 2 ? std::atoi(argv[2]) : 9;
  std::FILE* f = std::fopen(argv[1], "rb");
  if (f == nullptr) die("cannot open the corpus", 0);
  // Blocks hold 64 KiB each and are big: keep them on the heap.
  std::vector<Block>* blocks = new std::vector<Block>();
  std::size_t total = 0;
  for (;;) {
    blocks->emplace_back();
    Block& bl = blocks->back();
    bl.raw.len = std::fread(bl.raw.data, 1, 65536, f);
    if (bl.raw.len == 0) {
      blocks->pop_back();
      break;
    }
    total += bl.raw.len;
  }
  std::fclose(f);
  const std::size_t n = blocks->size();

  // Interoperation, both ways.
  std::vector<char> back(65536);
  In out;
  std::size_t size_blaise = 0;
  std::size_t size_ref = 0;
  for (std::size_t i = 0; i < n; i++) {
    Block& bl = (*blocks)[i];
    if (!b::f_compress(bl.raw, bl.blaise).ok()) die("Blaise could not compress", i);
    const int got = LZ4_decompress_safe(reinterpret_cast<const char*>(bl.blaise.data), back.data(),
                                        static_cast<int>(bl.blaise.len), 65536);
    if (got != static_cast<int>(bl.raw.len) || std::memcmp(back.data(), bl.raw.data, bl.raw.len) != 0)
      die("liblz4 does not decode Blaise's block to the input", i);
    bl.ref.resize(LZ4_compressBound(65536));
    const int c = LZ4_compress_default(reinterpret_cast<const char*>(bl.raw.data), bl.ref.data(),
                                       static_cast<int>(bl.raw.len), static_cast<int>(bl.ref.size()));
    if (c <= 0) die("liblz4 could not compress", i);
    bl.ref.resize(static_cast<std::size_t>(c));
    Packed p;
    std::memcpy(p.data, bl.ref.data(), bl.ref.size());
    p.len = bl.ref.size();
    if (!b::f_decompress(p, out).ok() || out.len != bl.raw.len ||
        std::memcmp(out.data, bl.raw.data, out.len) != 0)
      die("Blaise does not decode liblz4's block to the input", i);
    size_blaise += bl.blaise.len;
    size_ref += bl.ref.size();
  }

  std::vector<double> tc_ref, tc_bz, td_ref, td_bz;
  std::vector<char> scratch(LZ4_compressBound(65536));
  Packed packed;
  std::uint64_t sink = 0;
  for (int r = 0; r < rounds; r++) {
    double t = now_s();
    for (const Block& bl : *blocks)
      sink += static_cast<std::uint64_t>(LZ4_compress_default(
          reinterpret_cast<const char*>(bl.raw.data), scratch.data(), static_cast<int>(bl.raw.len),
          static_cast<int>(scratch.size())));
    tc_ref.push_back(now_s() - t);
    t = now_s();
    for (const Block& bl : *blocks) {
      if (!b::f_compress(bl.raw, packed).ok()) die("Blaise could not compress", 0);
      sink += packed.len;
    }
    tc_bz.push_back(now_s() - t);
    t = now_s();
    for (const Block& bl : *blocks)
      sink += static_cast<std::uint64_t>(LZ4_decompress_safe(bl.ref.data(), back.data(),
                                                             static_cast<int>(bl.ref.size()), 65536));
    td_ref.push_back(now_s() - t);
    t = now_s();
    for (const Block& bl : *blocks) {
      if (!b::f_decompress(bl.blaise, out).ok()) die("Blaise could not decompress", 0);
      sink += out.len;
    }
    td_bz.push_back(now_s() - t);
  }
  const double mb = static_cast<double>(total) / 1e6;
  std::printf("corpus %zu bytes in %zu blocks; interoperates both ways (check %llu)\n", total, n,
              static_cast<unsigned long long>(sink % 1000));
  std::printf("%-8s %10s %14s %14s\n", "impl", "ratio", "compress MB/s", "decompress MB/s");
  std::printf("%-8s %10.3f %14.0f %14.0f\n", "liblz4", static_cast<double>(total) / size_ref,
              mb / median(tc_ref), mb / median(td_ref));
  std::printf("%-8s %10.3f %14.0f %14.0f\n", "blaise", static_cast<double>(total) / size_blaise,
              mb / median(tc_bz), mb / median(td_bz));
  delete blocks;
  return 0;
}
