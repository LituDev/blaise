#include <atomic>
inline std::atomic<int> pool_count{0};
inline int* pool_make(int n) { ++pool_count; return new int(n); }
inline void pool_free(int* p) { --pool_count; delete p; }
inline int pool_live() { return pool_count; }
