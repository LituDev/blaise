// The processor's own counters on an Apple chip, through the private
// frameworks that Instruments uses. macOS gives them to root only; anyone
// else gets the first two, which it keeps for each process. Elsewhere there are none.
#pragma once
#ifdef __APPLE__
#include <dlfcn.h>
#include <libproc.h>
#include <unistd.h>

#include <cstddef>
#include <cstdint>
#include <cstdio>

namespace counters {

inline constexpr const char* names[] = {"FIXED_CYCLES", "FIXED_INSTRUCTIONS", "BRANCH_MISPRED_NONSPEC",
                                        "ST_MEM_ORDER_VIOL_LD_NONSPEC", "L1D_CACHE_MISS_LD_NONSPEC", "MAP_STALL"};
inline constexpr const char* titles[] = {"cycles", "instr", "mispred", "order", "L1 miss", "stall"};
inline constexpr int count = 6;

struct State {
  int (*read)(std::uint32_t, std::uint32_t, std::uint64_t*) = nullptr;
  std::size_t map[32] = {};
  bool all = false;
};
inline State state;

template <class F>
F sym(void* lib, const char* name) {
  return reinterpret_cast<F>(dlsym(lib, name));
}

inline bool open_all() {
  void* perf = dlopen("/System/Library/PrivateFrameworks/kperf.framework/kperf", RTLD_LAZY);
  void* data = dlopen("/System/Library/PrivateFrameworks/kperfdata.framework/kperfdata", RTLD_LAZY);
  if (perf == nullptr || data == nullptr) return false;
  using U32 = std::uint32_t;
  auto force = sym<int (*)(int)>(perf, "kpc_force_all_ctrs_set");
  auto counting = sym<int (*)(U32)>(perf, "kpc_set_counting");
  auto thread = sym<int (*)(U32)>(perf, "kpc_set_thread_counting");
  auto config = sym<int (*)(U32, std::uint64_t*)>(perf, "kpc_set_config");
  state.read = sym<int (*)(U32, U32, std::uint64_t*)>(perf, "kpc_get_thread_counters");
  auto db_create = sym<int (*)(const char*, void**)>(data, "kpep_db_create");
  auto cfg_create = sym<int (*)(void*, void**)>(data, "kpep_config_create");
  auto cfg_force = sym<int (*)(void*)>(data, "kpep_config_force_counters");
  auto event = sym<int (*)(void*, const char*, void**)>(data, "kpep_db_event");
  auto add = sym<int (*)(void*, void**, U32, U32*)>(data, "kpep_config_add_event");
  auto classes_of = sym<int (*)(void*, U32*)>(data, "kpep_config_kpc_classes");
  auto map_of = sym<int (*)(void*, std::size_t*, std::size_t)>(data, "kpep_config_kpc_map");
  auto regs_of = sym<int (*)(void*, std::uint64_t*, std::size_t)>(data, "kpep_config_kpc");
  if (!force || !counting || !thread || !config || !state.read || !db_create || !cfg_create || !cfg_force || !event ||
      !add || !classes_of || !map_of || !regs_of)
    return false;
  if (force(1) != 0) return false;  // not root
  void* db = nullptr;
  void* cfg = nullptr;
  if (db_create(nullptr, &db) != 0 || cfg_create(db, &cfg) != 0 || cfg_force(cfg) != 0) return false;
  for (const char* n : names) {
    void* ev = nullptr;
    U32 err = 0;
    if (event(db, n, &ev) != 0 || add(cfg, &ev, 1, &err) != 0) {
      std::fprintf(stderr, "no counter %s\n", n);
      return false;
    }
  }
  U32 classes = 0;
  std::uint64_t regs[32] = {};
  if (classes_of(cfg, &classes) != 0 || map_of(cfg, state.map, sizeof state.map) != 0 ||
      regs_of(cfg, regs, sizeof regs) != 0)
    return false;
  return config(classes, regs) == 0 && counting(classes) == 0 && thread(classes) == 0;
}

inline void open() { state.all = open_all(); }
inline int shown() { return state.all ? count : 2; }

struct Sample {
  double v[count];
};
inline Sample now() {
  Sample s{};
  if (!state.all) {
    rusage_info_v4 u{};
    proc_pid_rusage(getpid(), RUSAGE_INFO_V4, reinterpret_cast<rusage_info_t*>(&u));
    s.v[0] = static_cast<double>(u.ri_cycles);
    s.v[1] = static_cast<double>(u.ri_instructions);
    return s;
  }
  std::uint64_t raw[32] = {};
  state.read(0, 32, raw);
  for (int i = 0; i < count; i++) s.v[i] = static_cast<double>(raw[state.map[i]]);
  return s;
}

}  // namespace counters
#else
#include <cstdio>
#include <cstdlib>

namespace counters {

inline constexpr const char* titles[] = {"cycles"};
inline constexpr int count = 1;

struct Sample {
  double v[count];
};
inline Sample now() { return {}; }
inline int shown() { return count; }
inline void open() {
  std::fprintf(stderr, "COUNT=1 is for macOS\n");
  std::exit(1);
}

}  // namespace counters
#endif
