// benhoyt/inih against the Blaise port in examples/ini.
extern "C" {
#include "ini.h"
}

#include <cstring>
#include <fstream>
#include <iterator>
#include <string>

#include "../bench.hpp"
#include "bzini.cpp"

namespace p = m_config__ini;
using Vec = bz::Vec<std::uint8_t>;

static int record(void* u, const char* s, const char* n, const char* v) {
  *static_cast<std::string*>(u) += std::string(s) + "|" + n + "|" + v + "\n";
  return 1;
}

struct Sum { std::uint64_t n; };
static int count(void* u, const char* s, const char* n, const char* v) {
  static_cast<Sum*>(u)->n += static_cast<unsigned char>(*s) + static_cast<unsigned char>(*n) * 3 + static_cast<unsigned char>(*v) * 5;
  return 1;
}

static void set(Vec& t, const std::string& s) {
  if (!t.reserve(s.size() + 1)) bench::die("memory");
  std::memcpy(t.data, s.data(), s.size());
  t.len = s.size();
}

// inih keeps 49 bytes of a section or a name.
static std::string cut(const std::string& s, p::Span_ a, std::size_t most) { return s.substr(a.at_, std::min<std::size_t>(a.len_, most)); }

int main(int argc, char** argv) {
  std::vector<std::string> files;
  for (int i = 1; i < argc; i++) {
    std::ifstream f(argv[i], std::ios::binary);
    files.emplace_back(std::istreambuf_iterator<char>(f), std::istreambuf_iterator<char>());
  }
  bench::Random r{77};
  Vec t{};
  int checked = 0, entries = 0, bad = 0;
  static const char* const parts[] = {"[", "]", "=", ":", ";", "#", " ", "\t", "\n", "\n", "\r\n", "a", "name", "= v", "[s]\n", " ;", "\n ", "x = 1\n", "\xEF\xBB\xBF", "\v", "\f", "\xE9"};
  for (int i = 0; i < 300000; i++) {
    std::string s;
    if (i < static_cast<int>(files.size())) s = files[i];
    else if (i % 2 == 0 && !files.empty()) {
      s = files[r.next() % files.size()];
      for (int k = 0; k < 4 && !s.empty(); k++) s.replace(r.next() % s.size(), r.next() % 3, parts[r.next() % 22]);
    } else
      for (std::uint32_t k = r.next() % 40; k > 0; k--) s += parts[r.next() % 22];
    // Past 198 bytes a line is one inih cuts, and this port does not.
    std::size_t run = 0, longest = 0;
    for (const char c : s) run = c == '\n' ? 0 : run + 1, longest = std::max(longest, run);
    if (longest > 198) continue;
    std::string a, b;
    const int err = ini_parse_string_length(s.data(), s.size(), record, &a);
    set(t, s);
    p::Reader_ rd = p::f_start();
    while (const auto e = p::f_next(t, rd)) {
      b += cut(s, e->section_, 49) + "|" + cut(s, e->name_, 49) + "|" + cut(s, e->value_, 1000) + "\n";
      entries++;
    }
    if (a != b || err != static_cast<int>(rd.bad_)) { std::printf("%s\n---\n%s---\n%s%d %d\n", s.c_str(), a.c_str(), b.c_str(), err, static_cast<int>(rd.bad_)); bench::die("the entries differ"); }
    bad += err != 0;
    checked++;
  }
  std::printf("same entries for %d texts, %d entries, %d texts with a bad line\n", checked, entries, bad);

  auto time = [&](const char* what, const std::string& s) {
    set(t, s);
    bench::compare(what, double(s.size()), "MB/s",
        [&] { Sum u{0}; (void)ini_parse_string_length(s.data(), s.size(), count, &u); bench::keep(u); },
        [&] {
          Sum u{0};
          auto at = [&](p::Span_ x) -> std::uint64_t { return x.len_ == 0 ? 0 : t.data[x.at_]; };
          p::Reader_ rd = p::f_start();
          while (const auto e = p::f_next(t, rd)) u.n += at(e->section_) + at(e->name_) * 3 + at(e->value_) * 5;
          bench::keep(u);
        });
  };
  std::string conf, prose, terse;
  for (int i = 0; i < 4000; i++) {
    const std::string n = std::to_string(i);
    if (i % 10 == 0) conf += "\n; the settings of service " + n + "\n[service." + n + "]\n", terse += "[" + n + "]\n";
    conf += "setting_" + n + " = some value " + n + (i % 7 == 0 ? " ; why it is so\n" : "\n");
    prose += "description_" + n + " = a longer line of text that says what this is for, as people write them\n  and goes on with a second line, indented, up to about here\n";
    terse += "k" + n + "=" + n + "\n";
  }
  time("a configuration", conf);
  time("long values", prose);
  time("short lines", terse);
}
