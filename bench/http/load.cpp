// The latency side of bench/http: sends requests at a fixed rate over keep-alive
// connections, one at a time on each, and says how long the answers took. A request
// counts from when it was due, also when the connection was still busy, so a server that
// stops for a moment pays for all that waited (wrk leaves those out).
//
//   load PORT CONNECTIONS THREADS REQUESTS_A_SECOND SECONDS
#include <arpa/inet.h>
#include <netinet/tcp.h>
#include <sys/epoll.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <unistd.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string_view>
#include <thread>
#include <vector>

using Clock = std::chrono::steady_clock;
constexpr std::string_view ask = "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n";
constexpr std::size_t buckets = 2'000'000;  // a microsecond each

struct Conn {
  int fd = -1;
  std::uint64_t due = 0, sent = 0;  // how many were due, and how many are sent
  std::size_t got = 0;
  bool busy = false;
};

static std::size_t whole = 0;  // the bytes of an answer, the same for each

static void fail(const char* what) {
  std::perror(what);
  std::exit(1);
}

static int dial(int port) {
  const int fd = ::socket(AF_INET, SOCK_STREAM, 0);
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_port = htons(static_cast<std::uint16_t>(port));
  a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  if (::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof a) != 0) fail("connect");
  const int on = 1;
  ::setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, &on, sizeof on);
  return fd;
}

int main(int argc, char** argv) {
  if (argc != 6) return 2;
  const int port = std::atoi(argv[1]);
  const std::size_t conns = std::strtoul(argv[2], nullptr, 10),
                    threads = std::strtoul(argv[3], nullptr, 10);
  const double rate = std::atof(argv[4]) / static_cast<double>(threads),
               seconds = std::atof(argv[5]);
  {
    const int fd = dial(port);
    char b[4096];
    if (::send(fd, ask.data(), ask.size(), 0) < 0) fail("send");
    ::usleep(100'000);
    const ssize_t n = ::recv(fd, b, sizeof b, 0);
    if (n <= 0) fail("recv");
    whole = static_cast<std::size_t>(n);
    ::close(fd);
  }
  std::vector<std::vector<std::uint32_t>> seen(threads, std::vector<std::uint32_t>(buckets));
  std::vector<std::thread> all;
  std::atomic<std::size_t> ready{0};
  std::atomic<Clock::rep> from{0};
  for (std::size_t t = 0; t < threads; ++t)
    all.emplace_back([&, t] {
      std::vector<Conn> cs(conns / threads);
      const int ep = ::epoll_create1(0);
      for (std::size_t i = 0; i < cs.size(); ++i) {
        cs[i].fd = dial(port);
        epoll_event e{.events = EPOLLIN, .data = {.u64 = i}};
        ::epoll_ctl(ep, EPOLL_CTL_ADD, cs[i].fd, &e);
      }
      // The clock starts once every connection of every thread stands.
      const auto t0 = Clock::now();
      if (++ready == threads)
        from = (Clock::now() + std::chrono::milliseconds(300)).time_since_epoch().count();
      while (from == 0) std::this_thread::yield();
      const Clock::time_point start{Clock::duration(from.load())};
      if (std::getenv("TRACE") != nullptr)
        std::fprintf(stderr, "thread %zu waited %.3f s for the others to connect\n", t,
                     std::chrono::duration<double>(Clock::now() - t0).count());
      const auto n = static_cast<double>(cs.size());
      const auto due_at = [&](std::size_t c, std::uint64_t j) {  // in seconds from start
        return (static_cast<double>(j) * n + static_cast<double>(c)) / rate;
      };
      const auto send = [&](Conn& c) {
        if (::send(c.fd, ask.data(), ask.size(), 0) != static_cast<ssize_t>(ask.size()))
          fail("send");
        c.busy = true;
      };
      std::uint64_t k = 0;
      epoll_event es[256];
      char b[4096];
      for (;;) {
        const double now = std::chrono::duration<double>(Clock::now() - start).count();
        if (now > seconds) break;
        for (; static_cast<double>(k) / rate <= now && now >= 0; ++k) {
          Conn& c = cs[k % cs.size()];
          ++c.due;
          if (!c.busy) send(c);
        }
        const int got = ::epoll_wait(ep, es, 256, 0);
        for (int i = 0; i < got; ++i) {
          const std::size_t at = es[i].data.u64;
          Conn& c = cs[at];
          const ssize_t r = ::recv(c.fd, b, sizeof b, 0);
          if (r <= 0) fail("the server closed a connection");
          if ((c.got += static_cast<std::size_t>(r)) < whole) continue;
          c.got = 0;
          c.busy = false;
          const double end = std::chrono::duration<double>(Clock::now() - start).count();
          const double was = due_at(at, c.sent++);
          if (was > 0.5)
            ++seen[t][std::min(buckets - 1, static_cast<std::size_t>((end - was) * 1e6))];
          if (c.sent < c.due) send(c);
        }
      }
    });
  for (auto& t : all) t.join();
  std::uint64_t n = 0;
  for (std::size_t i = 0; i < buckets; ++i) {
    for (std::size_t t = 1; t < threads; ++t) seen[0][i] += seen[t][i];
    n += seen[0][i];
  }
  std::printf("%.0f/s", static_cast<double>(n) / (seconds - 0.5));
  for (const double p : {0.5, 0.99, 0.999}) {
    std::uint64_t sum = 0;
    std::size_t i = 0;
    while (i < buckets - 1 &&
           (sum += seen[0][i]) < static_cast<std::uint64_t>(p * static_cast<double>(n)))
      ++i;
    std::printf(" %zu", i);
  }
  std::printf("\n");
}
