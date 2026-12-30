// How long a light task waits for a worker behind the parts of a loop, of several
// lengths. A loop in main leaves one worker free, one in a light task has them all.
// Build:
//   c++ -std=c++20 -O2 -DBZ_TRUST_PROOFS -I internal/emit bench/parallel/behind.cpp
#define BZ_PARALLEL 1
#define BZ_LIGHT_MAX 4096
#include "blaise.hpp"

namespace {

using bz::i128;
using Clock = std::chrono::steady_clock;
namespace light = bz::light;
namespace task = bz::task;

constexpr const char* nowhere[] = {"?", "?", "?"};

double us(Clock::duration d) { return std::chrono::duration<double, std::micro>(d).count(); }

void work(double most) {
  const auto start = Clock::now();
  while (us(Clock::now() - start) < most) {
  }
}

std::atomic<unsigned> ended = 0;

// Late notes how long after it was due it ran: at once, or after some ms.
struct Late : light::Frame {
  Clock::time_point* due;
  double* late;
  std::uint32_t ms;
  Late(Frame* up, Clock::time_point* d, double* l, std::uint32_t m)
      : Frame(up, &run_, nowhere), due(d), late(l), ms(m) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Late*>(f);
    if (h->s == 0 && h->ms != 0) {
      h->s = 1;
      *h->due = task::deadline(h->ms);
      if (light::park(h, light::ticket(h), *h->due)) return false;
    }
    light::settle(h->task);
    *h->late = us(Clock::now() - *h->due);
    ++ended;
    return true;
  }
};

// tasks sends 200 tasks, 2 ms apart, and prints how late they were.
void tasks(const char* name, double part, std::uint32_t ms) {
  static std::array<Clock::time_point, 200> due;
  static std::array<double, 200> late;
  ended = 0;
  for (std::size_t i = 0; i < due.size(); ++i) {
    std::this_thread::sleep_for(std::chrono::milliseconds(2));
    due[i] = Clock::now();
    if (!light::go<Late, BZ_LIGHT_MAX, Clock::time_point*, double*, std::uint32_t>(262144, &due[i],
                                                                                   &late[i], ms)
             .ok())
      std::abort();
  }
  while (ended != due.size()) std::this_thread::yield();
  std::sort(late.begin(), late.end());
  std::printf("%6.0f us  %-10s %8.0f %8.0f %8.0f\n", part, name, late[100], late[180], late[199]);
}

// Loops runs one loop after the other until it is told to stop.
struct Loops : light::Frame {
  double part;
  const std::atomic<bool>* stop;
  std::atomic<bool>* over;
  Loops(Frame* up, double p, const std::atomic<bool>* s, std::atomic<bool>* o)
      : Frame(up, &run_, nowhere), part(p), stop(s), over(o) {}
  static void run(double part, const std::atomic<bool>& stop) {
    while (!stop)
      bz::parallel<std::uint32_t, 32>(
          0, std::max(100, static_cast<int>(100000 / part)), 1,
          [&](i128, i128, i128) { work(part); }, nullptr);
  }
  static bool run_(Frame* f) {
    auto* h = static_cast<Loops*>(f);
    run(h->part, *h->stop);
    *h->over = true;
    return true;
  }
};

}  // namespace

int main() {
  for (const bool in_task : {false, true}) {
    std::printf("the loop is in %s\n", in_task ? "a light task" : "main");
    std::printf("a part     a task      median      90%%     worst (us late)\n");
    for (const double part : {0.0, 10.0, 100.0, 1000.0, 10000.0}) {
      std::atomic<bool> stop = part == 0;
      std::atomic<bool> over = !in_task;
      if (in_task &&
          !light::go<Loops, BZ_LIGHT_MAX, double, const std::atomic<bool>*, std::atomic<bool>*>(
               262144, part, &stop, &over)
               .ok())
        std::abort();
      std::thread sends([&] {
        tasks("queued", part, 0);
        tasks("deadline", part, 5);
        stop = true;
      });
      if (!in_task) Loops::run(part, stop);
      sends.join();
      while (!over) std::this_thread::yield();
    }
  }
  std::fflush(stdout);
  std::_Exit(0);
}
