// A library that calls back when its contract says that it does not.
#include <atomic>
#include <thread>

inline void (*late_kept)(int) = nullptr;

inline void late_keep(void (*f)(int)) {
  late_kept = f;
  f(1);
}
inline void late_call(int i) { late_kept(i); }
inline void late_thread() { std::thread(late_kept, 1).join(); }
inline void late_crowd(void (*f)(int)) {
  std::atomic<bool> go = false;
  const auto run = [&] {
    while (!go) {
    }
    for (int i = 0; i < 1000000; ++i) f(1);
  };
  std::thread a(run);
  std::thread b(run);
  go = true;
  a.join();
  b.join();
}
