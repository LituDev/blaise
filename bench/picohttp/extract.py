# Pulls every PARSE("...", last_len, exp, "comment") out of picohttpparser's test.c,
# grouped by the test function it sits in, into a C table.
import re, sys
src = open(sys.argv[1], encoding="latin-1").read()
kinds = [("request", "static void test_request"), ("response", "static void test_response"), ("headers", "static void test_headers")]
ends = "static void test_chunked_at_once"
out = ["struct tcase { const char *kind; const char *s; size_t len; size_t last_len; const char *comment; };",
       "static const struct tcase cases[] = {"]
pat = re.compile(r'PARSE\(("(?:[^"\\]|\\.)*"),\s*(.+?),\s*(-?\d+),\s*("(?:[^"\\]|\\.)*")\);')
for i, (kind, marker) in enumerate(kinds):
    a = src.index(marker)
    b = src.index(kinds[i + 1][1]) if i + 1 < len(kinds) else src.index(ends)
    for m in pat.finditer(src[a:b]):
        s, last, exp, comment = m.groups()
        out.append('  {"%s", %s, sizeof(%s) - 1, %s, %s},' % (kind, s, s, last, comment))
out.append("};")
open(sys.argv[2], "w").write("\n".join(out) + "\n")
print(len(out) - 3, "cases")
