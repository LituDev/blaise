/* Runs the original parser on each case and prints what it returns. */
#include <stdio.h>
#include <string.h>
#include "picohttpparser.h"
#include "cases.h"

static void span(const char *base, const char *p, size_t n) { printf(" %ld %zu", p ? (long)(p - base) : -1L, n); }

int main(void)
{
    for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
        const struct tcase *c = &cases[i];
        struct phr_header h[64];
        size_t nh = 64;
        const char *a, *b;
        size_t al, bl;
        int minor, status, r;
        printf("%s\t%s\t%zu\t", c->kind, c->comment, c->last_len);
        for (size_t k = 0; k < c->len; k++) printf("%02x", (unsigned char)c->s[k]);
        if (c->kind[2] == 'q') {
            r = phr_parse_request(c->s, c->len, &a, &al, &b, &bl, &minor, h, &nh, c->last_len);
            printf("\t%d", r);
            if (r > 0) { span(c->s, a, al); span(c->s, b, bl); printf(" %d", minor); }
        } else if (c->kind[2] == 's') {
            r = phr_parse_response(c->s, c->len, &minor, &status, &a, &al, h, &nh, c->last_len);
            printf("\t%d", r);
            if (r > 0) { printf(" %d %d", minor, status); span(c->s, a, al); }
        } else {
            r = phr_parse_headers(c->s, c->len, h, &nh, c->last_len);
            printf("\t%d", r);
        }
        if (r > 0) {
            printf("\t%zu", nh);
            for (size_t k = 0; k < nh; k++) { span(c->s, h[k].name, h[k].name_len); span(c->s, h[k].value, h[k].value_len); }
        }
        printf("\n");
    }
    return 0;
}
