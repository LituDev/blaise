#pragma once
#include <cstdlib>
inline long g_live = 0;               // the library's own state, not thread safe
inline void* lib_alloc() { ++g_live; return std::malloc(1); }
inline void lib_free(void* p) { --g_live; std::free(p); }
inline void lib_play(void (*)(int)) {}
