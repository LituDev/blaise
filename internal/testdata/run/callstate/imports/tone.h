// A library that calls back in each of the ways a contract can name.
#include <chrono>
#include <thread>

struct tone_event {
  int kind;
  float x;
  const char* name;
};
using tone_seen = void (*)(void* user, const tone_event* e);
using tone_fill = void (*)(void* user, float* samples, int frames);

inline tone_seen tone_handler = nullptr;

inline void tone_each(const int* xs, int n, int (*f)(const int*, int)) {
  for (int i = 0; i < n; ++i)
    if (f(xs + i, n - i) == 0) return;
}

inline void tone_poll(int n) {
  for (int i = 0; i < n; ++i) {
    const tone_event e{i, static_cast<float>(i) / 2, "key"};
    if (tone_handler != nullptr) tone_handler(nullptr, &e);
  }
}

// It calls f on a thread of its own, and waits for it to end.
inline float tone_play(tone_fill f, int times) {
  float last = 0;
  std::thread([&] {
    float buf[8] = {};
    for (int i = 0; i < times; ++i) f(nullptr, buf, 4);
    last = buf[7];
  }).join();
  return last;
}
