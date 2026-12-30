// The three loops of src/main.blz in C++, with the same parts: on one thread, or
// on a pool of threads that takes them from a counter. Same output.
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <thread>
#include <vector>

constexpr std::size_t most = 1048576;
static float x[most], dx[most];
static std::uint32_t n_[most];
static std::uint64_t got = 0;

// The least a pool does: wake all, take parts from an atomic counter, wait for
// all. Results go to an array with a place for each part.
class Pool {
  std::mutex m_;
  std::condition_variable go_, done_;
  void (*run_)(void*, std::size_t) = nullptr;
  void* with_ = nullptr;
  std::size_t count_ = 0;
  std::atomic<std::size_t> next_{0};
  unsigned busy_ = 0, round_ = 0;
  unsigned size_;

  void work() {
    for (std::size_t i; (i = next_.fetch_add(1)) < count_;) run_(with_, i);
  }

 public:
  explicit Pool(unsigned n) : size_(n) {
    for (unsigned i = 1; i < n; i++)
      std::thread([this] {
        unsigned seen = 0;
        std::unique_lock<std::mutex> g(m_);
        for (;;) {
          go_.wait(g, [&] { return round_ != seen; });
          seen = round_;
          g.unlock();
          work();
          g.lock();
          if (--busy_ == 0) done_.notify_one();
        }
      }).detach();
  }
  template <class F>
  void run(std::size_t count, F f) {
    if (size_ == 1 || count == 1) {
      for (std::size_t i = 0; i < count; i++) f(i);
      return;
    }
    {
      const std::lock_guard<std::mutex> g(m_);
      run_ = [](void* p, std::size_t i) { (*static_cast<F*>(p))(i); };
      with_ = &f;
      count_ = count;
      next_ = 0;
      busy_ = size_ - 1;
      ++round_;
    }
    go_.notify_all();
    work();
    std::unique_lock<std::mutex> g(m_);
    done_.wait(g, [&] { return busy_ == 0; });
  }
};

static Pool* pool;

template <class F>
static void parts(std::size_t n, std::size_t size, F f) {
  pool->run((n + size - 1) / size, [&](std::size_t i) {
    const std::size_t at = i * size;
    f(i, at, at + size < n ? at + size : n);
  });
}

__attribute__((noinline)) static void once(int kind, std::size_t n) {
  if (kind == 0) {
    parts(n, 1024, [](std::size_t, std::size_t at, std::size_t end) {
      for (std::size_t i = at; i < end; i++) x[i] = x[i] * 0.999F + dx[i];
    });
  } else if (kind == 1) {
    static std::uint64_t gave[most / 4096 + 1];
    parts(n, 4096, [](std::size_t k, std::size_t at, std::size_t end) {
      std::uint64_t sum = 0;
      for (std::size_t i = at; i < end; i++) sum += n_[i];
      gave[k] = sum;
    });
    std::uint64_t sum = 0;
    for (std::size_t k = 0; k < (n + 4095) / 4096; k++) sum += gave[k];
    got = sum;
  } else {
    parts(n, 64, [](std::size_t, std::size_t at, std::size_t end) {
      for (std::size_t i = at; i < end; i++) {
        std::uint32_t v = n_[i];
        for (int k = 0; k < 100; k++) v = v * 1664525U + 1013904223U;
        n_[i] = v;
      }
    });
  }
}

static long long millis() {
  using namespace std::chrono;
  return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

int main() {
  const char* e = std::getenv("BLAISE_WORKERS");
  pool = new Pool(e != nullptr ? static_cast<unsigned>(std::atoi(e)) : std::thread::hardware_concurrency());
  for (std::size_t i = 0; i < most; i++) x[i] = 1, dx[i] = 0.5F, n_[i] = 7;
  const char* names[] = {"Move", "Sum", "Mix"};
  for (int kind = 0; kind < 3; kind++)
    for (std::size_t n = 256; n <= most; n *= 4) {
      long long best = 1LL << 60, times = 1;
      for (int tries = 0; tries < 5;) {
        const long long from = millis();
        for (long long i = 0; i < times; i++) once(kind, n);
        const long long took = millis() - from;
        if (took < 20) {
          times *= 2;
          continue;
        }
        best = std::min(best, took * 1000000 / times);
        tries++;
      }
      std::printf("%s %zu %lld %llu\n", names[kind], n, best, static_cast<unsigned long long>(got));
      std::fflush(stdout);
    }
  std::fflush(stdout);
  std::_Exit(0);
}
