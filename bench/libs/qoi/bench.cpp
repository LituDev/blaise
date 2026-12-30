// phoboslab/qoi against the Blaise port in examples/qoi. Checks that both
// give the same bytes on every image and on mutated files, then times them.
// Both allocate their output anew at each call.
#define QOI_IMPLEMENTATION
#define QOI_NO_STDIO
#include "qoi.h"
#define STB_IMAGE_IMPLEMENTATION
#define STBI_ONLY_PNG
#include "stb_image.h"

#include <cstring>
#include <string>

#include "../bench.hpp"
#include "bzqoi.cpp"

namespace q = m_image__qoi;
using Vec = bz::Vec<std::uint8_t>;

struct Image {
  std::string name;
  std::vector<std::uint8_t> px;
  std::uint32_t w, h;
  std::uint8_t ch;
};

static Vec vec(const std::uint8_t* p, std::size_t n) {
  Vec v;
  if (!v.reserve(n)) bench::die("memory");
  std::memcpy(v.data, p, n);
  v.len = n;
  return v;
}

static Image synth(const char* name, int kind, std::uint8_t ch) {
  Image im{name, {}, 1024, 1024, ch};
  bench::Random r{88172645463325252ULL};
  for (std::uint32_t y = 0; y < im.h; y++)
    for (std::uint32_t x = 0; x < im.w; x++) {
      std::uint8_t c[4];
      if (kind == 0) {  // like a photo: gradients with grain
        const std::uint32_t n = r.next();
        c[0] = static_cast<std::uint8_t>(x / 5 + (n & 7));
        c[1] = static_cast<std::uint8_t>(y / 6 + ((n >> 3) & 7));
        c[2] = static_cast<std::uint8_t>((x + y) / 9 + ((n >> 6) & 3));
      } else if (kind == 1) {  // like a window: flat areas and edges
        const bool on = (x / 90 + y / 40) % 3 == 0 || (y % 16 == 3 && x % 7 < 3);
        c[0] = on ? 32 : 240;
        c[1] = on ? 90 : 240;
        c[2] = on ? 200 : 244;
      } else {
        const std::uint32_t n = r.next();
        std::memcpy(c, &n, 3);
      }
      c[3] = 255;
      im.px.insert(im.px.end(), c, c + ch);
    }
  return im;
}

static q::Desc_ desc(const Image& im) {
  q::Desc_ d;
  d.width_ = im.w;
  d.height_ = im.h;
  d.channels_ = static_cast<std::uint8_t>(im.ch);
  return d;
}

static void check_decode(const std::uint8_t* f, std::size_t n) {
  qoi_desc d;
  void* ref = qoi_decode(f, static_cast<int>(n), &d, 0);
  const Vec in = vec(f, n);
  Vec out;
  auto got = q::f_decode(in, out);
  if (got.ok() != (ref != nullptr)) bench::die("one decoder refuses what the other takes");
  if (ref != nullptr) {
    const std::size_t size = std::size_t{d.width} * d.height * d.channels;
    if (out.len != size || std::memcmp(out.data, ref, size) != 0) bench::die("decoded pixels differ");
  }
  std::free(ref);
}

int main(int argc, char** argv) {
  std::vector<Image> images;
  for (int i = 1; i < argc; i++) {
    int w, h, ch;
    if (stbi_info(argv[i], &w, &h, &ch) == 0) bench::die(argv[i]);
    const int want = ch == 4 ? 4 : 3;
    std::uint8_t* p = stbi_load(argv[i], &w, &h, &ch, want);
    if (p == nullptr) bench::die(argv[i]);
    const std::string path = argv[i];
    images.push_back({path.substr(path.rfind('/') + 1),
                      {p, p + std::size_t(w) * std::size_t(h) * std::size_t(want)},
                      std::uint32_t(w), std::uint32_t(h), std::uint8_t(want)});
    stbi_image_free(p);
  }
  images.push_back(synth("photo-like", 0, 3));
  images.push_back(synth("window-like", 1, 4));
  images.push_back(synth("random", 2, 3));

  bench::Random r{42};
  const char* fz = std::getenv("FUZZ");
  const int fuzz = fz != nullptr ? std::atoi(fz) : 20000;
  std::vector<std::vector<std::uint8_t>> files;
  for (const Image& im : images) {
    const qoi_desc d{im.w, im.h, im.ch, 0};
    int n = 0;
    auto* ref = static_cast<std::uint8_t*>(qoi_encode(im.px.data(), &d, &n));
    const Vec px = vec(im.px.data(), im.px.size());
    Vec out;
    if (!q::f_encode(px, desc(im), out).ok()) bench::die("encode");
    if (out.len != std::size_t(n) || std::memcmp(out.data, ref, out.len) != 0) bench::die("files differ");
    check_decode(ref, std::size_t(n));
    files.emplace_back(ref, ref + n);
    std::free(ref);
  }
  for (int i = 0; i < fuzz; i++) {
    // A small header over a piece of a real file, then a few bytes changed.
    const auto& f = files[r.next() % files.size()];
    const std::size_t n = 22 + r.next() % 600;
    std::vector<std::uint8_t> m(f.begin(), f.begin() + static_cast<long>(std::min(n, f.size())));
    m[4] = m[5] = m[6] = m[8] = m[9] = m[10] = 0;
    m[7] = std::uint8_t(r.next() % 40);
    m[11] = std::uint8_t(r.next() % 40);
    for (std::uint32_t k = r.next() % 12; k > 0; k--) {
      const std::size_t at = r.next() % 64 == 0 ? r.next() % 14 : 14 + r.next() % (m.size() - 14);
      if (at != 4 && at != 5 && at != 8 && at != 9) m[at] = std::uint8_t(r.next());
    }
    check_decode(m.data(), m.size());
  }
  std::printf("same output on %zu images and %d mutated files\n", images.size(), fuzz);

  for (std::size_t i = 0; i < images.size(); i++) {
    const Image& im = images[i];
    const qoi_desc d{im.w, im.h, im.ch, 0};
    const Vec px = vec(im.px.data(), im.px.size());
    const Vec file = vec(files[i].data(), files[i].size());
    const double pixels = double(im.w) * im.h;
    const int reps = std::max(1, int(2e6 / pixels));
    bench::compare(("qoi encode " + im.name).c_str(), pixels * reps, "Mpx/s",
        [&] { for (int k = 0; k < reps; k++) { int n; void* p = qoi_encode(px.data, &d, &n); bench::keep(p); std::free(p); } },
        [&] { for (int k = 0; k < reps; k++) { Vec o; (void)q::f_encode(px, desc(im), o); bench::keep(o); } });
    bench::compare(("qoi decode " + im.name).c_str(), pixels * reps, "Mpx/s",
        [&] { for (int k = 0; k < reps; k++) { qoi_desc g; void* p = qoi_decode(file.data, int(file.len), &g, 0); bench::keep(p); std::free(p); } },
        [&] { for (int k = 0; k < reps; k++) { Vec o; (void)q::f_decode(file, o); bench::keep(o); } });
  }
}
