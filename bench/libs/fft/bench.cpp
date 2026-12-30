// KISS FFT (mborgerding/kissfft, 32-bit floats) against the Blaise port in
// examples/fft.
#include "kiss_fft.h"

#include <cmath>
#include <memory>
#include <string>

#include "../bench.hpp"
#include "bzfft.cpp"

namespace f = m_signal__fft;
using Points = bz::List<f::Complex_, 4096>;

int main() {
  bench::Random r{5};
  auto plan = std::make_unique<f::Plan_>();
  auto in = std::make_unique<Points>(), out = std::make_unique<Points>();
  std::vector<kiss_fft_cpx> kin(4096), kout(4096);
  auto fill = [&](int n) {
    in->len = static_cast<std::size_t>(n);
    for (int i = 0; i < n; i++) {
      kin[i].r = in->data[i].re_ = static_cast<float>(r.next() % 2001) / 1000 - 1;
      kin[i].i = in->data[i].im_ = static_cast<float>(r.next() % 2001) / 1000 - 1;
    }
  };
  int checked = 0;
  double worst = 0;
  for (int n = 1; n <= 4096; n += n < 260 ? 1 : 137) {
    for (int inv = 0; inv < 2; inv++) {
      fill(n);
      kiss_fft_cfg cfg = kiss_fft_alloc(n, inv, nullptr, nullptr);
      kiss_fft(cfg, kin.data(), kout.data());
      if (!f::f_prepare(static_cast<std::uint16_t>(n), inv != 0, *plan).ok()) bench::die("no plan");
      if (!f::f_transform(*plan, *in, *out).ok() || out->len != static_cast<std::size_t>(n)) bench::die("no transform");
      double err = 0, size = 0;
      for (int i = 0; i < n; i++) {
        err += std::pow(kout[i].r - out->data[i].re_, 2) + std::pow(kout[i].i - out->data[i].im_, 2);
        size += std::pow(kout[i].r, 2) + std::pow(kout[i].i, 2);
      }
      // Both round at every step, in a different order for some.
      const double rel = std::sqrt(err / size);
      worst = std::max(worst, rel);
      if (!(rel < 1e-5)) { std::printf("n %d inverse %d: %g\n", n, inv, rel); bench::die("the spectra differ"); }
      kiss_fft_free(cfg);
      checked++;
    }
  }
  std::printf("same spectrum for %d transforms, to %.1g of its size\n", checked, worst);
  for (const int n : {64, 256, 480, 1000, 1024, 2048, 4096}) {
    fill(n);
    kiss_fft_cfg cfg = kiss_fft_alloc(n, 0, nullptr, nullptr);
    (void)f::f_prepare(static_cast<std::uint16_t>(n), false, *plan);
    const int reps = std::max(1, (1 << 19) / n);
    bench::compare(("FFT of " + std::to_string(n)).c_str(), double(n) * reps, "Mpoint/s",
        [&] { for (int k = 0; k < reps; k++) { kiss_fft(cfg, kin.data(), kout.data()); bench::keep(kout[0]); } },
        [&] { for (int k = 0; k < reps; k++) { (void)f::f_transform(*plan, *in, *out); bench::keep(*out); } });
    kiss_fft_free(cfg);
  }
}
