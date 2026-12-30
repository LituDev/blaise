// What the machine is doing, as macOS and Linux say it.
#ifndef PULSE_HOST
#define PULSE_HOST
#include <cstdint>
#include <cstdio>
#include <cstring>
#ifdef __APPLE__
#include <mach/mach.h>
#include <net/if.h>
#include <net/if_dl.h>
#include <net/route.h>
#include <sys/socket.h>
#include <sys/sysctl.h>
#endif

namespace host {
// cores puts in busy and total what each core has done since it started, in
// ticks, and gives the number of cores, or -1.
inline int cores(std::uint64_t* busy, std::uint64_t* total, int cap) {
#ifdef __APPLE__
  natural_t n = 0;
  processor_info_array_t info = nullptr;
  mach_msg_type_number_t size = 0;
  static const host_t self = mach_host_self();
  if (host_processor_info(self, PROCESSOR_CPU_LOAD_INFO, &n, &info, &size) != KERN_SUCCESS)
    return -1;
  const int count = static_cast<int>(n) < cap ? static_cast<int>(n) : cap;
  for (int i = 0; i < count; i++) {
    const auto* t = reinterpret_cast<const unsigned*>(info) + (CPU_STATE_MAX * i);
    busy[i] = std::uint64_t{t[CPU_STATE_USER]} + t[CPU_STATE_SYSTEM] + t[CPU_STATE_NICE];
    total[i] = busy[i] + t[CPU_STATE_IDLE];
  }
  vm_deallocate(mach_task_self(), reinterpret_cast<vm_address_t>(info), size * sizeof(integer_t));
  return count;
#else
  std::FILE* f = std::fopen("/proc/stat", "r");
  if (f == nullptr) return -1;
  char line[512];
  int count = 0;
  while (count < cap && std::fgets(line, sizeof line, f) != nullptr) {
    unsigned id = 0;
    unsigned long long t[8] = {};
    if (std::sscanf(line, "cpu%u %llu %llu %llu %llu %llu %llu %llu %llu", &id, &t[0], &t[1], &t[2],
                    &t[3], &t[4], &t[5], &t[6], &t[7]) < 5)
      continue;
    std::uint64_t all = 0;
    for (const unsigned long long x : t) all += x;
    total[count] = all;
    busy[count] = all - t[3] - t[4];
    count++;
  }
  std::fclose(f);
  return count == 0 ? -1 : count;
#endif
}

// memory gives the bytes in use and in all.
inline bool memory(std::uint64_t* used, std::uint64_t* all) {
#ifdef __APPLE__
  std::size_t size = sizeof *all;
  if (sysctlbyname("hw.memsize", all, &size, nullptr, 0) != 0) return false;
  vm_statistics64_data_t v{};
  mach_msg_type_number_t n = HOST_VM_INFO64_COUNT;
  static const host_t self = mach_host_self();
  if (host_statistics64(self, HOST_VM_INFO64, reinterpret_cast<host_info64_t>(&v), &n) !=
      KERN_SUCCESS)
    return false;
  *used = (std::uint64_t{v.active_count} + v.wire_count + v.compressor_page_count) * vm_page_size;
  return true;
#else
  std::FILE* f = std::fopen("/proc/meminfo", "r");
  if (f == nullptr) return false;
  char line[256];
  unsigned long long sum = 0;
  unsigned long long left = 0;
  while (std::fgets(line, sizeof line, f) != nullptr) {
    std::sscanf(line, "MemTotal: %llu", &sum);
    std::sscanf(line, "MemAvailable: %llu", &left);
  }
  std::fclose(f);
  *all = sum * 1024;
  *used = (sum - left) * 1024;
  return sum >= left && sum > 0;
#endif
}

// network gives the bytes that came and went on every interface but the
// machine's own loop, since they started.
inline bool network(std::uint64_t* in, std::uint64_t* out) {
  *in = 0;
  *out = 0;
#ifdef __APPLE__
  int mib[] = {CTL_NET, PF_ROUTE, 0, 0, NET_RT_IFLIST2, 0};
  alignas(8) static char buf[262144];
  std::size_t size = sizeof buf;
  if (sysctl(mib, 6, buf, &size, nullptr, 0) != 0) return false;
  for (std::size_t at = 0; at + sizeof(if_msghdr) <= size;) {
    if_msghdr m;
    std::memcpy(&m, buf + at, sizeof m);
    if (m.ifm_msglen == 0) break;
    if (m.ifm_type == RTM_IFINFO2 && at + sizeof(if_msghdr2) <= size) {
      if_msghdr2 m2;
      std::memcpy(&m2, buf + at, sizeof m2);
      if ((m2.ifm_flags & IFF_LOOPBACK) == 0) {
        *in += m2.ifm_data.ifi_ibytes;
        *out += m2.ifm_data.ifi_obytes;
      }
    }
    at += m.ifm_msglen;
  }
  return true;
#else
  std::FILE* f = std::fopen("/proc/net/dev", "r");
  if (f == nullptr) return false;
  char line[512];
  while (std::fgets(line, sizeof line, f) != nullptr) {
    char name[64];
    unsigned long long i = 0;
    unsigned long long o = 0;
    if (std::sscanf(line, " %63[^:]: %llu %*u %*u %*u %*u %*u %*u %*u %llu", name, &i, &o) == 3 &&
        std::strcmp(name, "lo") != 0) {
      *in += i;
      *out += o;
    }
  }
  std::fclose(f);
  return true;
#endif
}
}  // namespace host
#endif
