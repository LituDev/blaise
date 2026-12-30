// stb_perlin.h against the Blaise port in examples/perlin.
#define STB_PERLIN_IMPLEMENTATION
#include "stb_perlin.h"

#include <cmath>

#include "../bench.hpp"
#include "perlin.cpp"

namespace p = m_noise__perlin;

static p::Point_ pt(float x, float y, float z) {
  p::Point_ r;
  r.x_ = x;
  r.y_ = y;
  r.z_ = z;
  return r;
}
static p::Period_ per(int x, int y, int z) {
  p::Period_ r;
  r.x_ = static_cast<std::uint16_t>(x);
  r.y_ = static_cast<std::uint16_t>(y);
  r.z_ = static_cast<std::uint16_t>(z);
  return r;
}

// The compilers may fuse a multiply and an add in one version and not in the
// other, so the last bits may differ.
static float worst = 0;
static void same(float a, float b) {
  const float d = std::fabs(a - b);
  worst = std::max(worst, d);
  if (!(d <= 4e-6f * std::max(1.0f, std::fabs(a)))) {
    std::printf("%.9g and %.9g\n", a, b);
    bench::die("the noise differs");
  }
}

int main() {
  bench::Random r{7};
  const int n = 65536;
  std::vector<p::Point_> at;
  const p::Fractal_ f = [] {
    p::Fractal_ made;
    made.lacunarity_ = 2.0f;
    made.gain_ = 0.5f;
    made.octaves_ = 6;
    return made;
  }();
  auto coord = [&] { return (static_cast<float>(r.next() % 2000000) - 1000000.0f) / 997.0f; };
  for (int i = 0; i < n; i++) at.push_back(pt(coord(), coord(), coord()));
  for (const auto& q : at) {
    const float x = q.x_, y = q.y_, z = q.z_;
    const int pow2 = 1 << (r.next() % 9), any = static_cast<int>(r.next() % 257);
    const auto seed = static_cast<std::uint8_t>(r.next());
    same(stb_perlin_noise3_seed(x, y, z, pow2, 0, 16, seed), p::f_noise(q, per(pow2, 0, 16), seed));
    same(stb_perlin_noise3_wrap_nonpow2(x, y, z, any, 3, 0, seed), p::f_noise_any(q, per(any, 3, 0), seed));
    same(stb_perlin_fbm_noise3(x, y, z, 2, 0.5f, 6), p::f_fbm(q, f));
    same(stb_perlin_turbulence_noise3(x, y, z, 2, 0.5f, 6), p::f_turbulence(q, f));
    same(stb_perlin_ridge_noise3(x, y, z, 2, 0.5f, 1, 6), p::f_ridge(q, f, 1));
  }
  std::printf("same noise at %d points, to %.1g\n", n, worst);

  auto run = [&](const char* what, auto&& a, auto&& b) {
    bench::compare(what, n * 4.0, "M/s",
        [&] { float s = 0; for (int k = 0; k < 4; k++) for (const auto& q : at) s += a(q); bench::keep(s); },
        [&] { float s = 0; for (int k = 0; k < 4; k++) for (const auto& q : at) s += b(q); bench::keep(s); });
  };
  // The periods as a caller has them, not as constants to compile in.
  volatile int zero = 0, a = 100, b = 7, c = 33;
  const int z = zero, wa = a, wb = b, wc = c;
  const auto none = per(z, z, z);
  run("perlin noise3", [z](const p::Point_& q) { return stb_perlin_noise3(q.x_, q.y_, q.z_, z, z, z); },
      [&](const p::Point_& q) { return p::f_noise(q, none, 0); });
  run("perlin noise3 any period", [=](const p::Point_& q) { return stb_perlin_noise3_wrap_nonpow2(q.x_, q.y_, q.z_, wa, wb, wc, 5); },
      [w = per(wa, wb, wc)](const p::Point_& q) { return p::f_noise_any(q, w, 5); });
  run("perlin fbm, 6 octaves", [](const p::Point_& q) { return stb_perlin_fbm_noise3(q.x_, q.y_, q.z_, 2, 0.5f, 6); },
      [&](const p::Point_& q) { return p::f_fbm(q, f); });
  run("perlin turbulence, 6 octaves", [](const p::Point_& q) { return stb_perlin_turbulence_noise3(q.x_, q.y_, q.z_, 2, 0.5f, 6); },
      [&](const p::Point_& q) { return p::f_turbulence(q, f); });
  run("perlin ridge, 6 octaves", [](const p::Point_& q) { return stb_perlin_ridge_noise3(q.x_, q.y_, q.z_, 2, 0.5f, 1, 6); },
      [&](const p::Point_& q) { return p::f_ridge(q, f, 1); });
}
