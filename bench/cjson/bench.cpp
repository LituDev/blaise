// bench/cjson/bench.cpp compares the Blaise port of cJSON (bench/ports/cjson)
// with the original, in one program:
//
//   bench ROUNDS FILE...      times parsing and printing each file
//   bench check FILE...       compares the two on each file
//   bench fuzz N SEED FILE... compares them on N inputs mutated from the files
//   bench edits N SEED FILE... parses N such inputs with both, then makes
//                             the same random changes to both trees
//
// A comparison parses the input with both, and holds them to the same
// outcome: failure at the same offset, or the same end offset, the same
// tree (kinds, numbers, ints, strings, names and links, read through the
// port's public functions), the same text from both printers and from both
// cJSON_Minify. `edits` compares the trees again after each change, and
// what each change answered.

#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

extern "C" {
#include "cJSON.h"
}
#include "cjson.cpp"

namespace t = m_json__tree;
namespace e = m_json__edit;
namespace pr = m_json__printer;
namespace ch = m_json__chars;
using In = bz::List<std::uint8_t, 16777216>;
using Out = bz::List<std::uint8_t, 16777216>;

static In in_buf, text_a, text_b;
static Out out_buf;

static void load(const std::string& s) {
  std::memcpy(in_buf.data, s.data(), s.size());
  in_buf.len = s.size();
}

static std::string why;

static bool differ(const char* what, long long a, long long b) {
  char m[160];
  std::snprintf(m, sizeof m, "%s: original %lld, port %lld", what, a, b);
  why = m;
  return false;
}

// Walks both trees side by side.
static bool same_tree(const cJSON* c, t::NodeId_ id) {
  const cJSON* head_c = c;
  const t::NodeId_ head = id;
  const cJSON* before_c = nullptr;
  t::NodeId_ before = id;
  for (;;) {
    auto links = t::f_info(id);
    if (!links.ok()) return differ("stale node", 0, 1);
    auto back = links.val().prev_;
    if ((c->prev != nullptr) != back.has_value()) return differ("has prev", c->prev != nullptr, back.has_value());
    if (before_c && back && ((c->prev == before_c) != (*back == before))) return differ("prev is the value before", c->prev == before_c, *back == before);
    auto k = t::f_kind(id);
    if (!k.ok()) return differ("stale node", 0, 1);
    static const int types[] = {cJSON_Invalid, cJSON_NULL, cJSON_False, cJSON_True, cJSON_Number, cJSON_String, cJSON_Array, cJSON_Object};
    int kind = types[static_cast<int>(k.val())];
    if ((c->type & 0xFF) != kind) return differ("kind", c->type & 0xFF, kind);
    if (c->valueint != t::f_whole(id).val()) return differ("valueint", c->valueint, t::f_whole(id).val());
    double d = t::f_number(id).val();
    if (std::memcmp(&d, &c->valuedouble, sizeof d) != 0) return differ("valuedouble bits", 0, 1);
    if (!t::f_text(id, false, text_a).ok() || !t::f_text(id, true, text_b).ok()) return differ("string read", 0, 1);
    const char* vs = c->valuestring ? c->valuestring : "";
    const char* nm = c->string ? c->string : "";
    if (std::strlen(vs) != text_a.len || std::memcmp(vs, text_a.data, text_a.len) != 0) return differ("valuestring length", (long long)std::strlen(vs), (long long)text_a.len);
    if (std::strlen(nm) != text_b.len || std::memcmp(nm, text_b.data, text_b.len) != 0) return differ("name length", (long long)std::strlen(nm), (long long)text_b.len);
    auto kid = t::f_child(id);
    if ((c->child != nullptr) != kid.has_value()) return differ("has child", c->child != nullptr, kid.has_value());
    if (c->child) {
      if (static_cast<long long>(cJSON_GetArraySize(c)) != static_cast<long long>(e::f_size(id))) return differ("size", cJSON_GetArraySize(c), e::f_size(id));
      if (!same_tree(c->child, *kid)) return false;
    }
    auto nx = t::f_next(id);
    if ((c->next != nullptr) != nx.has_value()) return differ("has next", c->next != nullptr, nx.has_value());
    if (!c->next) {
      auto first = t::f_info(head).val().prev_;
      if (head_c->prev && first && ((head_c->prev == c) != (*first == id))) return differ("first points back at last", head_c->prev == c, *first == id);
      return true;
    }
    before_c = c;
    before = id;
    c = c->next;
    id = *nx;
  }
}

// Looks each member of each object up by name in both, both ways.
static bool same_lookups(const cJSON* c, t::NodeId_ id) {
  for (const cJSON* m = c->child; m; m = m->next) {
    if ((c->type & 0xFF) == cJSON_Object && m->string) {
      std::size_t n = std::strlen(m->string);
      std::memcpy(text_a.data, m->string, n);
      text_a.len = n;
      for (int exact = 0; exact < 2; exact++) {
        const cJSON* hit = exact ? cJSON_GetObjectItemCaseSensitive(c, m->string) : cJSON_GetObjectItem(c, m->string);
        auto got = t::f_member(id, text_a, exact != 0);
        if (!hit || !got) return differ("member found", hit != nullptr, got.has_value());
        long long want = 0, have = 0;
        for (const cJSON* x = c->child; x != hit; x = x->next) want++;
        for (auto x = t::f_child(id); x && !(*x == *got); x = t::f_next(*x)) have++;
        if (want != have) return differ("member index", want, have);
      }
    }
  }
  long long i = 0;
  for (const cJSON* m = c->child; m; m = m->next, i++) {
    auto got = e::f_item(id, static_cast<std::int32_t>(i));
    if (!got) return differ("item", i, -1);
    if (m->child && !same_lookups(m, *got)) return false;
  }
  return true;
}

enum Outcome { Accepted, Rejected, Capacity, Mismatch };

// cJSON_Minify on the input as a C string, against the port's.
static bool same_minify(const std::string& s) {
  std::string c(s.c_str());
  c.push_back('\0');
  cJSON_Minify(c.data());
  if (!ch::f_minify(in_buf, out_buf).ok()) return differ("minify worked", 1, 0);
  std::size_t n = std::strlen(c.c_str());
  if (n != out_buf.len || std::memcmp(c.data(), out_buf.data, n) != 0) return differ("minify length", (long long)n, (long long)out_buf.len);
  return true;
}

static Outcome compare(const std::string& s) {
  if (s.size() > 16777216) return Capacity;
  load(s);
  if (!same_minify(s)) return Mismatch;
  const char* end = nullptr;
  cJSON* c = cJSON_ParseWithLengthOpts(s.data(), s.size(), &end, 0);
  auto r = t::f_parse(in_buf);
  if (!r.ok() && (r.err() == t::JsonError_::NoRoom_)) {
    cJSON_Delete(c);
    return Capacity;
  }
  if ((c != nullptr) != r.ok()) {
    differ("accepted", c != nullptr, r.ok());
    if (c) cJSON_Delete(c);
    if (r.ok()) (void)t::f_delete(r.val().root_);
    return Mismatch;
  }
  if (!c) {
    long long want = s.empty() ? 0 : cJSON_GetErrorPtr() - s.data();
    long long have = t::f_error_position();
    if (t::t_nodes.len != 0) { differ("nodes left after a failed parse", 0, (long long)t::t_nodes.len); return Mismatch; }
    if (want != have) { differ("error position", want, have); return Mismatch; }
    return Rejected;
  }
  bool ok = true;
  auto root = r.val().root_;
  if (end - s.data() != static_cast<long long>(r.val().end_)) ok = differ("parse end", end - s.data(), r.val().end_);
  ok = ok && same_tree(c, root) && same_lookups(c, root);
  for (int formatted = 0; ok && formatted < 2; formatted++) {
    char* text = formatted ? cJSON_Print(c) : cJSON_PrintUnformatted(c);
    auto p = pr::f_print(root, formatted != 0, out_buf);
    if (!text || !p.ok()) {
      ok = differ(formatted ? "formatted print worked" : "print worked", text != nullptr, p.ok());
    } else if (std::strlen(text) != out_buf.len || std::memcmp(text, out_buf.data, out_buf.len) != 0) {
      ok = differ(formatted ? "formatted print length" : "print length", (long long)std::strlen(text), (long long)out_buf.len);
    }
    std::free(text);
  }
  cJSON_Delete(c);
  if (!t::f_delete(root).ok()) ok = differ("delete worked", 1, 0);
  if (ok && t::t_nodes.len != 0) ok = differ("nodes left after delete", 0, (long long)t::t_nodes.len);
  if (ok && t::s_store.bytes_.len != 0) ok = differ("string bytes left after delete", 0, (long long)t::s_store.bytes_.len);
  return ok ? Accepted : Mismatch;
}

static std::string slurp(const char* path) {
  std::string s;
  if (FILE* f = std::fopen(path, "rb")) {
    char b[65536];
    for (std::size_t n; (n = std::fread(b, 1, sizeof b, f)) > 0;) s.append(b, n);
    std::fclose(f);
  }
  return s;
}

static void dump(const std::string& s) {
  std::printf("  input (%zu bytes): ", s.size());
  for (std::size_t i = 0; i < s.size() && i < 200; i++) {
    unsigned char ch = static_cast<unsigned char>(s[i]);
    if (ch >= 32 && ch < 127 && ch != '\\') std::putchar(ch); else std::printf("\\x%02x", ch);
  }
  std::printf("\n");
}

static std::uint64_t rng_state = 1;
static std::uint32_t rnd(std::uint32_t n) {
  rng_state = rng_state * 6364136223846793005ULL + 1442695040888963407ULL;
  return static_cast<std::uint32_t>(rng_state >> 33) % n;
}

static std::string mutate(const std::vector<std::string>& seeds) {
  static const char* const bits[] = {"\"", "\\", "\\u", "\\ud83d\\ude00", "\\u0000", "[", "]", "{", "}", ",", ":", " ", "\n", "null", "true", "false", "-", "0", "1e", "1E+", ".5", "123456789012", "1e400", "-0.0", "0.1", "\"a\":", "\xEF\xBB\xBF", "\t", "/", "\x7f", "\x01"};
  std::string s = seeds[rnd(static_cast<std::uint32_t>(seeds.size()))];
  if (s.size() > 4096) s.resize(4096);
  int edits = 1 + static_cast<int>(rnd(4));
  for (int e = 0; e < edits; e++) {
    std::uint32_t at = s.empty() ? 0 : rnd(static_cast<std::uint32_t>(s.size()) + 1);
    switch (rnd(7)) {
      case 0: if (!s.empty()) s[rnd(static_cast<std::uint32_t>(s.size()))] = static_cast<char>(rnd(256)); break;
      case 1: s.insert(at, bits[rnd(sizeof bits / sizeof bits[0])]); break;
      case 2: if (!s.empty()) s.erase(rnd(static_cast<std::uint32_t>(s.size())), 1 + rnd(4)); break;
      case 3: s.resize(at); break;
      case 4: { const std::string& o = seeds[rnd(static_cast<std::uint32_t>(seeds.size()))]; if (!o.empty()) { std::uint32_t from = rnd(static_cast<std::uint32_t>(o.size())); s.insert(at, o.substr(from, 1 + rnd(40))); } break; }
      case 5: if (!s.empty()) { std::uint32_t from = rnd(static_cast<std::uint32_t>(s.size())); s.insert(at, s.substr(from, 1 + rnd(24))); } break;
      case 6: s.insert(at, std::string(1 + rnd(1200), rnd(2) ? '[' : '{')); break;
    }
  }
  return s;
}

// One value in both trees.
struct Both {
  cJSON* c;
  t::NodeId_ id;
};

static const char* const names[] = {"a", "A", "b", "key", "Key", "KEY", "", "name", "a\"b", "caf\xc3\xa9", "x\ty", "long name with spaces"};
static const double numbers[] = {0, 1, -1, 0.5, 1e300, -1e300, 2147483647.0, 2147483648.0, -2147483649.0, 1.0000000000000002, 3.141592653589793, 1e-7, 123456789012345678.0};

static In name_buf;
static const In& bytes(const char* s) {
  name_buf.len = std::strlen(s);
  std::memcpy(name_buf.data, s, name_buf.len);
  return name_buf;
}

static std::uint32_t kids(const cJSON* c) {
  std::uint32_t n = 0;
  for (const cJSON* x = c->child; x; x = x->next) n++;
  return n;
}

// A value somewhere under `root`, the same one in both, and what holds it.
static Both pick(Both root, Both* parent) {
  Both at = root;
  if (parent) *parent = {nullptr, root.id};
  while (at.c->child && rnd(3) != 0) {
    std::uint32_t i = rnd(kids(at.c));
    Both in{cJSON_GetArrayItem(at.c, static_cast<int>(i)), *e::f_item(at.id, static_cast<std::int32_t>(i))};
    if (parent) *parent = at;
    at = in;
  }
  return at;
}

// A new value that belongs to nothing, the same in both.
static Both fresh() {
  switch (rnd(7)) {
    case 0: return {cJSON_CreateNull(), t::f_create(t::Kind_::Null_).val()};
    case 1: return {cJSON_CreateTrue(), t::f_create(t::Kind_::True_).val()};
    case 2: return {cJSON_CreateFalse(), t::f_create(t::Kind_::False_).val()};
    case 3: { double d = numbers[rnd(sizeof numbers / sizeof numbers[0])]; return {cJSON_CreateNumber(d), e::f_number(d).val()}; }
    case 4: { const char* s = names[rnd(sizeof names / sizeof names[0])]; return {cJSON_CreateString(s), e::f_string(bytes(s)).val()}; }
    case 5: return {cJSON_CreateArray(), t::f_create(t::Kind_::Array_).val()};
    default: return {cJSON_CreateObject(), t::f_create(t::Kind_::Object_).val()};
  }
}

static bool agree(const char* what, bool a, bool b) {
  return a == b ? true : differ(what, a, b);
}

static void drop(Both v) {
  cJSON_Delete(v.c);
  (void)t::f_delete(v.id);
}

// Puts a value that belongs to nothing somewhere in the tree, or drops it.
static bool place(Both root, Both v) {
  Both to = pick(root, nullptr);
  const char* name = names[rnd(sizeof names / sizeof names[0])];
  std::uint32_t at = rnd(kids(to.c) + 2);
  bool a = false, b = false;
  switch (rnd(4)) {
    case 0: a = cJSON_AddItemToArray(to.c, v.c); b = e::f_add(to.id, v.id).val(); break;
    case 1: a = cJSON_AddItemToObject(to.c, name, v.c); b = e::f_add_named(to.id, bytes(name), v.id).val(); break;
    case 2: a = cJSON_InsertItemInArray(to.c, static_cast<int>(at), v.c); b = e::f_insert(to.id, static_cast<std::int32_t>(at), v.id).val(); break;
    default: drop(v); return true;
  }
  if (!a && !b) drop(v);
  return agree("added", a, b);
}

// One random change, made to both trees.
static bool edit_once(Both root) {
  Both parent{nullptr, root.id};
  Both at = pick(root, &parent);
  const char* name = names[rnd(sizeof names / sizeof names[0])];
  bool exact = rnd(2) != 0;
  int i = static_cast<int>(rnd(kids(at.c) + 2));
  switch (rnd(14)) {
    case 0: return place(root, fresh());
    case 1: {
      cJSON* d = cJSON_DetachItemFromArray(at.c, i);
      auto r = e::f_detach_at(at.id, i);
      if (!agree("detached by index", d != nullptr, r.ok())) return false;
      return d ? place(root, {d, r.val()}) : true;
    }
    case 2: {
      cJSON* d = exact ? cJSON_DetachItemFromObjectCaseSensitive(at.c, name) : cJSON_DetachItemFromObject(at.c, name);
      auto r = e::f_detach_named(at.id, bytes(name), exact);
      if (!agree("detached by name", d != nullptr, r.ok())) return false;
      return d ? place(root, {d, r.val()}) : true;
    }
    case 3: {
      if (!parent.c) return true;
      cJSON* d = cJSON_DetachItemViaPointer(parent.c, at.c);
      bool b = e::f_detach(parent.id, at.id).val();
      if (!agree("detached", d != nullptr, b)) return false;
      return d ? place(root, at) : true;
    }
    case 4:
      cJSON_DeleteItemFromArray(at.c, i);
      return agree("deleted by index", true, e::f_delete_at(at.id, i).ok());
    case 5:
      if (exact) cJSON_DeleteItemFromObjectCaseSensitive(at.c, name); else cJSON_DeleteItemFromObject(at.c, name);
      return agree("deleted by name", true, e::f_delete_named(at.id, bytes(name), exact).ok());
    case 6: {
      Both v = fresh();
      bool a = cJSON_ReplaceItemInArray(at.c, i, v.c), b = e::f_replace_at(at.id, i, v.id).val();
      if (!a && !b) drop(v);
      return agree("replaced by index", a, b);
    }
    case 7: {
      Both v = fresh();
      bool a = exact ? cJSON_ReplaceItemInObjectCaseSensitive(at.c, name, v.c) : cJSON_ReplaceItemInObject(at.c, name, v.c);
      bool b = e::f_replace_named(at.id, bytes(name), v.id, exact).val();
      if (!a && !b) drop(v);
      return agree("replaced by name", a, b);
    }
    case 8: {
      if (!parent.c) return true;
      Both v = fresh();
      bool a = cJSON_ReplaceItemViaPointer(parent.c, at.c, v.c), b = e::f_replace(parent.id, at.id, v.id).val();
      if (!a && !b) drop(v);
      return agree("replaced", a, b);
    }
    case 9: {
      bool deep = rnd(2) != 0;
      cJSON* d = cJSON_Duplicate(at.c, deep);
      auto r = e::f_duplicate(at.id, deep);
      if (!agree("duplicated", d != nullptr, r.ok())) return false;
      if (!d) return true;
      auto same = e::f_compare(at.id, r.val(), exact);
      if (same.ok() && !agree("copy compares equal", cJSON_Compare(at.c, d, exact), same.val())) return false;
      return place(root, {d, r.val()});
    }
    case 10: {
      Both x = pick(root, nullptr), y = pick(root, nullptr);
      auto same = e::f_compare(x.id, y.id, exact);
      return same.ok() ? agree("compared", cJSON_Compare(x.c, y.c, exact), same.val()) : true;
    }
    case 11: {
      double d = numbers[rnd(sizeof numbers / sizeof numbers[0])];
      cJSON_SetNumberHelper(at.c, d);
      return agree("number set", true, t::f_set_number(at.id, d).ok());
    }
    case 12:
      return agree("string set", cJSON_SetValuestring(at.c, name) != nullptr, e::f_set_string(at.id, bytes(name)).val());
    default: {
      bool a = cJSON_SetBoolValue(at.c, exact) != cJSON_Invalid;
      return agree("bool set", a, e::f_set_bool(at.id, exact).val());
    }
  }
}

static bool same_text_out(Both root, bool formatted) {
  auto p = pr::f_print(root.id, formatted, out_buf);
  if (!p.ok()) return p.err() == t::JsonError_::TooDeep_ ? true : differ("print worked", 1, 0);
  char* text = formatted ? cJSON_Print(root.c) : cJSON_PrintUnformatted(root.c);
  bool ok = text && std::strlen(text) == out_buf.len && std::memcmp(text, out_buf.data, out_buf.len) == 0;
  if (!ok) differ("print length after edits", text ? (long long)std::strlen(text) : -1, (long long)out_buf.len);
  std::free(text);
  return ok;
}

// cJSON_Duplicate stops at CJSON_CIRCULAR_LIMIT levels; so must the port,
// and both must delete a tree that deep.
static bool same_depth_limit() {
  for (int depth : {10000, 10001}) {
    Both root{cJSON_CreateArray(), t::f_create(t::Kind_::Array_).val()};
    Both at = root;
    for (int i = 0; i < depth; i++) {
      Both in{cJSON_CreateArray(), t::f_create(t::Kind_::Array_).val()};
      if (!cJSON_AddItemToArray(at.c, in.c) || !e::f_add(at.id, in.id).val()) return differ("deep add", 1, 0);
      at = in;
    }
    cJSON* d = cJSON_Duplicate(root.c, true);
    auto r = e::f_duplicate(root.id, true);
    bool ok = agree("deep duplicate", d != nullptr, r.ok());
    if (d) cJSON_Delete(d);
    if (r.ok()) ok = t::f_delete(r.val()).ok() && ok;
    cJSON_Delete(root.c);
    ok = t::f_delete(root.id).ok() && ok;
    if (ok && t::t_nodes.len != 0) ok = differ("nodes left after a deep delete", 0, (long long)t::t_nodes.len);
    if (!ok) return false;
  }
  return true;
}

// Parses `s` with both and makes the same changes to both trees.
static Outcome edit(const std::string& s) {
  if (s.size() > 16777216) return Capacity;
  load(s);
  cJSON* c = cJSON_ParseWithLength(s.data(), s.size());
  auto r = t::f_parse(in_buf);
  if (!c || !r.ok()) {
    if (c) cJSON_Delete(c);
    if (r.ok()) (void)t::f_delete(r.val().root_);
    return Rejected;
  }
  Both root{c, r.val().root_};
  bool ok = true;
  int steps = 1 + static_cast<int>(rnd(40));
  for (int k = 0; ok && k < steps; k++) {
    ok = edit_once(root) && same_tree(root.c, root.id);
    if (!ok) why += " (after change " + std::to_string(k + 1) + ")";
  }
  ok = ok && same_text_out(root, true) && same_text_out(root, false);
  if (ok && !t::f_compact().ok()) ok = differ("compact worked", 1, 0);
  ok = ok && same_tree(root.c, root.id) && same_text_out(root, false);
  cJSON_Delete(root.c);
  if (!t::f_delete(root.id).ok()) ok = ok && differ("delete worked", 1, 0);
  if (ok && t::t_nodes.len != 0) ok = differ("nodes left after delete", 0, (long long)t::t_nodes.len);
  return ok ? Accepted : Mismatch;
}

static bool editing = false;

static int run_compare(bool fuzz, int argc, char** argv) {
  std::vector<std::string> seeds;
  long long n = 0;
  int first = 2;
  if (fuzz) {
    n = std::atoll(argv[2]);
    rng_state = std::strtoull(argv[3], nullptr, 10);
    first = 4;
  }
  for (int i = first; i < argc; i++) {
    seeds.push_back(slurp(argv[i]));
    if (seeds.back().empty()) { std::fprintf(stderr, "%s: empty, or not read\n", argv[i]); return 2; }
  }
  if (seeds.empty()) { std::fprintf(stderr, "no files\n"); return 2; }
  long long counts[4] = {0, 0, 0, 0};
  long long total = fuzz ? n : static_cast<long long>(seeds.size());
  for (long long i = 0; i < total; i++) {
    // Most edited trees start from a file as it is: few mutated ones parse.
    bool whole = !fuzz || (editing && rnd(4) != 0);
    std::string s = !fuzz ? seeds[static_cast<std::size_t>(i)] : whole ? seeds[rnd(static_cast<std::uint32_t>(seeds.size()))] : mutate(seeds);
    Outcome o = editing ? edit(s) : compare(s);
    counts[o]++;
    if (o == Mismatch && counts[Mismatch] <= 10) {
      std::printf("MISMATCH %s%s\n  %s\n", fuzz ? "" : argv[first + i], fuzz ? "(mutated)" : "", why.c_str());
      dump(s);
      if (t::t_nodes.len != 0) { std::printf("  (stopping: the port's table is not empty)\n"); break; }
    }
  }
  std::printf("%lld inputs: %lld accepted, %lld rejected, %lld over the port's capacity; %lld mismatches\n", total, counts[Accepted], counts[Rejected], counts[Capacity], counts[Mismatch]);
  return counts[Mismatch] ? 1 : 0;
}

template <class F>
static double median_ms(int rounds, F f) {
  std::vector<double> ts;
  for (int r = 0; r < rounds; r++) {
    auto a = std::chrono::steady_clock::now();
    f();
    auto b = std::chrono::steady_clock::now();
    ts.push_back(std::chrono::duration<double, std::milli>(b - a).count());
  }
  std::sort(ts.begin(), ts.end());
  return ts[ts.size() / 2];
}

static volatile std::uint64_t sink;

// A control for the timing: the original with malloc replaced by a pointer
// that moves through one block, and free by nothing. It shows how much of
// the difference is the allocator and not the parser.
static char* bump_base;
static std::size_t bump_used;
static void* bump_alloc(std::size_t n) {
  void* p = bump_base + bump_used;
  bump_used += (n + 15) & ~static_cast<std::size_t>(15);
  return p;
}
static void bump_free(void*) {}

int main(int argc, char** argv) {
  if (argc >= 3 && std::strcmp(argv[1], "check") == 0) return run_compare(false, argc, argv);
  if (argc >= 5 && std::strcmp(argv[1], "fuzz") == 0) return run_compare(true, argc, argv);
  if (argc >= 5 && std::strcmp(argv[1], "edits") == 0) {
    editing = true;
    if (!same_depth_limit()) { std::printf("MISMATCH %s\n", why.c_str()); return 1; }
    return run_compare(true, argc, argv);
  }
  if (argc < 3) { std::fprintf(stderr, "usage: bench ROUNDS FILE... | check FILE... | fuzz N SEED FILE... | edits N SEED FILE...\n"); return 2; }
  int rounds = std::atoi(argv[1]);
  std::printf("%-20s %-9s %10s %12s %14s\n", "", "", "parse and", "print, own", "print, given");
  std::printf("%-20s %-9s %10s %12s %14s\n", "file", "", "delete", "memory", "buffer");
  std::printf("%-20s %-9s %10s %12s %14s\n", "", "", "MB/s", "MB/s", "MB/s");
  for (int i = 2; i < argc; i++) {
    std::string s = slurp(argv[i]);
    if (s.empty() || s.size() > 16777216) { std::printf("%s: skipped\n", argv[i]); continue; }
    if (compare(s) != Accepted) { std::printf("%s: the two differ (%s)\n", argv[i], why.c_str()); continue; }
    load(s);
    const char* base = std::strrchr(argv[i], '/');
    base = base ? base + 1 : argv[i];
    int reps = std::max(1, static_cast<int>(20000000 / s.size()));
    double mb = static_cast<double>(s.size()) * reps / 1e6;

    double cp = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { cJSON* c = cJSON_ParseWithLength(s.data(), s.size()); sink = sink + static_cast<std::uint64_t>(c->type); cJSON_Delete(c); } });
    cJSON* c = cJSON_ParseWithLength(s.data(), s.size());
    char* once = cJSON_PrintUnformatted(c);
    std::size_t printed = std::strlen(once);
    std::free(once);
    // The original printing as it does by default, into memory it grows,
    // and then into a buffer the caller gives it, as the port does.
    double cw = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { char* p = cJSON_PrintUnformatted(c); sink = sink + static_cast<unsigned char>(p[0]); std::free(p); } });
    static char fixed[16777216];
    double cf = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { cJSON_PrintPreallocated(c, fixed, sizeof fixed, 0); sink = sink + static_cast<unsigned char>(fixed[0]); } });
    cJSON_Delete(c);

    if (!bump_base) bump_base = static_cast<char*>(std::malloc(std::size_t{1} << 30));
    cJSON_Hooks bump = {bump_alloc, bump_free};
    cJSON_InitHooks(&bump);
    double cb = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { bump_used = 0; cJSON* c = cJSON_ParseWithLength(s.data(), s.size()); sink = sink + static_cast<std::uint64_t>(c->type); cJSON_Delete(c); } });
    cJSON_InitHooks(nullptr);

    double bp = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { auto r = t::f_parse(in_buf); sink = sink + r.val().end_; (void)t::f_delete(r.val().root_); } });
    auto r = t::f_parse(in_buf);
    double bw = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { (void)pr::f_print(r.val().root_, false, out_buf); sink = sink + out_buf.len; } });
    (void)t::f_delete(r.val().root_);

    // The port called as a C program calls it, through generated/cjson.h:
    // the input is copied in and the output copied out.
    const auto* bytes = reinterpret_cast<const std::uint8_t*>(s.data());
    auto* fixed_bytes = reinterpret_cast<std::uint8_t*>(fixed);
    double ep = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { cjson_json_tree_Parsed d; (void)cjson_json_tree_parse(bytes, s.size(), &d); sink = sink + d.end; (void)cjson_json_tree_delete(d.root); } });
    cjson_json_tree_Parsed doc;
    (void)cjson_json_tree_parse(bytes, s.size(), &doc);
    double ew = median_ms(rounds, [&] { for (int k = 0; k < reps; k++) { std::size_t n = 0; (void)cjson_json_printer_print(doc.root, false, fixed_bytes, sizeof fixed, &n); sink = sink + n; } });
    (void)cjson_json_tree_delete(doc.root);

    double out_mb = static_cast<double>(printed) * reps / 1e6;
    std::printf("%-20s %-9s %10.0f %12.0f %14.0f\n", base, "original", mb / (cp / 1e3), out_mb / (cw / 1e3), out_mb / (cf / 1e3));
    std::printf("%-20s %-9s %10.0f\n", "", "orig+bump", mb / (cb / 1e3));
    std::printf("%-20s %-9s %10.0f %12s %14.0f\n", "", "blaise", mb / (bp / 1e3), "", out_mb / (bw / 1e3));
    std::printf("%-20s %-9s %10.0f %12s %14.0f\n", "", "blaise C", mb / (ep / 1e3), "", out_mb / (ew / 1e3));
  }
  return 0;
}
