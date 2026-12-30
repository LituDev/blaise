// A header of the project's own: imports/low.contract names it.
#ifndef LOW_HPP
#define LOW_HPP
#include <cstddef>
#include <cstdint>
namespace low {
inline int turn(std::uint8_t* p, std::size_t n) {
  for (std::size_t i = 0; i < n; i++) p[i] ^= 0xFFU;
  return static_cast<int>(n);
}
}  // namespace low
#endif
