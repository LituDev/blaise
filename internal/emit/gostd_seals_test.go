package emit_test

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"math/big"
	"math/rand/v2"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// signer is a private key and both its forms in DER.
type signer struct {
	kind string
	key  crypto.Signer
	priv []byte
	pub  []byte
}

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

func newSigner(kind string, key crypto.Signer) signer {
	return signer{kind, key, must(x509.MarshalPKCS8PrivateKey(key)), must(x509.MarshalPKIXPublicKey(key.Public()))}
}

// signers are made once: RSA keys take a while.
var signers = sync.OnceValue(func() []signer {
	var out []signer
	for _, bits := range []int{1024, 2048, 3072} {
		out = append(out, newSigner("ss", must(rsa.GenerateKey(crand.Reader, bits))))
	}
	for _, c := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		out = append(out, newSigner("ec", must(ecdsa.GenerateKey(c, crand.Reader))))
	}
	_, ed, err := ed25519.GenerateKey(crand.Reader)
	return append(out, newSigner("ed", must(ed, err)))
})

func parts(xs ...[]byte) []byte {
	var out []byte
	for _, x := range xs {
		out = binary.LittleEndian.AppendUint16(out, uint16(len(x)))
		out = append(out, x...)
	}
	return out
}

func unpart(a []byte) (out [][]byte) {
	for len(a) > 0 {
		n := 2 + int(binary.LittleEndian.Uint16(a))
		out, a = append(out, a[2:n]), a[n:]
	}
	return out
}

func hashOf(digest []byte) crypto.Hash {
	return map[int]crypto.Hash{32: crypto.SHA256, 48: crypto.SHA384, 64: crypto.SHA512}[len(digest)]
}

// goVerifies says whether Go takes a signature.
func goVerifies(kind string, pub, xs, sig []byte) bool {
	k, err := x509.ParsePKIXPublicKey(pub)
	if err != nil {
		return false
	}
	switch k := k.(type) {
	case *rsa.PublicKey:
		if kind == "ss" {
			return rsa.VerifyPSS(k, hashOf(xs), xs, sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
		}
		return kind == "15" && rsa.VerifyPKCS1v15(k, hashOf(xs), xs, sig) == nil
	case *ecdsa.PublicKey:
		return kind == "ec" && ecdsa.VerifyASN1(k, xs, sig)
	case ed25519.PublicKey:
		return kind == "ed" && ed25519.Verify(k, xs, sig)
	}
	return false
}

func toSign(r *rand.Rand) (s signer, kind string, xs []byte) {
	s = signers()[r.IntN(len(signers()))]
	kind = s.kind
	if kind == "ss" && r.IntN(2) == 0 {
		kind = "15"
	}
	xs = make([]byte, []int{32, 48, 64}[r.IntN(3)])
	if len(s.pub) < 200 && s.kind == "ss" {
		xs = xs[:32] // 1024 bits have no room for more
	}
	for i := range xs {
		xs[i] = byte(r.Uint32())
	}
	return s, kind, xs
}

func goSign(s signer, kind string, xs []byte) []byte {
	var o crypto.SignerOpts = hashOf(xs)
	switch kind {
	case "ed":
		o = crypto.Hash(0)
	case "ss":
		o = &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hashOf(xs)}
	}
	return must(s.key.Sign(crand.Reader, xs, o))
}

// issued is a certificate and the key it is for.
type issued struct {
	cert *x509.Certificate
	key  signer
}

func pemOf(certs ...*x509.Certificate) []byte {
	var out []byte
	for _, c := range certs {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return out
}

// issue makes a certificate as Go does, by up, or by itself when that is nil.
func issue(up *issued, name string, key signer, change func(*x509.Certificate)) *issued {
	c := &x509.Certificate{
		SerialNumber: big.NewInt(rand.Int64()),
		Subject:      pkix.Name{CommonName: name, Organization: []string{"Example, Inc é"}},
		NotBefore:    time.Unix(1700000000, 0), NotAfter: time.Unix(1900000000, 0),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
	}
	change(c)
	if c.IsCA {
		c.KeyUsage |= x509.KeyUsageCertSign
	}
	parent, by := c, key
	if up != nil {
		parent, by = up.cert, up.key
	}
	der := must(x509.CreateCertificate(crand.Reader, c, parent, key.key.Public(), by.key))
	return &issued{must(x509.ParseCertificate(der)), key}
}

type family struct {
	root, other, middle, plain *issued
	leaves                     []*issued
}

var certs = sync.OnceValue(func() (f family) {
	keys := signers()[1:]
	ca := func(c *x509.Certificate) { c.IsCA = true }
	f.root = issue(nil, "Root", keys[0], ca)
	f.other = issue(nil, "Other", keys[2], ca)
	f.middle = issue(f.root, "Middle", keys[2], ca)
	host := func(names ...string) func(*x509.Certificate) {
		return func(c *x509.Certificate) {
			c.DNSNames, c.ExtKeyUsage = names, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}
	}
	// One that may not sign, and does.
	f.plain = issue(f.root, "plain.example.org", keys[3], host("plain.example.org"))
	for i, up := range []*issued{f.root, f.middle, f.other, f.plain} {
		f.leaves = append(f.leaves,
			issue(up, "x", keys[i], host("a.example.org", "*.b.example.org")),
			issue(up, "a.example.org", keys[5], func(c *x509.Certificate) {
				host()(c)
				c.IPAddresses = []net.IP{net.IPv4(10, 0, 0, 1), net.ParseIP("::1")}
			}),
			issue(up, "x", keys[i], func(c *x509.Certificate) { host("a.example.org")(c); c.NotAfter = time.Unix(1750000000, 0) }),
			issue(up, "x", keys[i], func(c *x509.Certificate) {
				host("a.example.org")(c)
				c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
			}))
	}
	return f
})

func chainArgs(r *rand.Rand) ([]byte, []byte) {
	f := certs()
	n := r.IntN(len(f.leaves))
	leaf := f.leaves[n]
	chain := []*x509.Certificate{leaf.cert}
	for _, c := range []*issued{f.middle, f.plain, f.root} {
		if r.IntN(3) > 0 {
			chain = append(chain, c.cert)
		}
	}
	roots := [][]*x509.Certificate{{f.root.cert}, {f.root.cert, f.other.cert}, {f.other.cert}, {f.middle.cert}, {leaf.cert}}[r.IntN(5)]
	if roots[0] == leaf.cert && n >= 12 {
		// Go trusts it whoever signed it; OpenSSL minds one that may not.
		roots[0] = f.root.cert
	}
	hosts := []string{"a.example.org", "a.example.org", "x.b.example.org", "b.example.org", "x.y.b.example.org", "A.Example.ORG", "10.0.0.1", "10.0.0.2", "::1", "example.org", "x"}
	at := []string{"1720000000000", "1720000000000", "1720000000000", "1600000000000", "1800000000000", "1950000000000"}
	return parts(pemOf(chain...), pemOf(roots...), []byte(hosts[r.IntN(len(hosts))]), []byte(at[r.IntN(len(at))])), nil
}

// goChain is what Go says of a chain. Of one with two faults the other may name
// either, so it gives all that are true.
func goChain(a []byte) (fine bool, faults map[string]bool) {
	p := unpart(a)
	var all []*x509.Certificate
	for rest := p[0]; ; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		all = append(all, must(x509.ParseCertificate(b.Bytes)))
	}
	o := x509.VerifyOptions{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	o.Roots.AppendCertsFromPEM(p[1])
	for _, c := range all[1:] {
		o.Intermediates.AddCert(c)
	}
	at := time.UnixMilli(must(strconv.ParseInt(string(p[3]), 10, 64)))
	host := string(p[2])
	faults = map[string]bool{}
	if all[0].VerifyHostname(host) != nil {
		faults["WrongName"] = true
	}
	if at.Before(all[0].NotBefore) || at.After(all[0].NotAfter) || at.Unix() >= 1900000000 {
		faults["Expired"] = true
	}
	o.CurrentTime = time.Unix(1720000000, 0)
	if _, err := all[0].Verify(o); err != nil {
		faults["Untrusted"] = true
	}
	o.CurrentTime, o.DNSName = at, host
	_, err := all[0].Verify(o)
	return err == nil, faults
}

func wantCert(a, _ []byte) ([]byte, bool) {
	c, err := x509.ParseCertificate(a)
	if err != nil {
		return nil, false
	}
	ca := "-"
	if c.IsCA {
		ca = "ca"
	}
	out := fmt.Appendf(nil, "%d\n%d\n%s\n%s\n%s\n%s\n%s\n", c.NotBefore.UnixMilli(), c.NotAfter.UnixMilli(), ca, c.Subject, c.Issuer, c.RawSubjectPublicKeyInfo, c.SerialNumber.Bytes())
	for _, n := range c.DNSNames {
		out = append(append(out, n...), '\n')
	}
	return out, true
}

func certArgs(r *rand.Rand) ([]byte, []byte) {
	f := certs()
	all := append([]*issued{f.root, f.other, f.middle, f.plain}, f.leaves...)
	return all[r.IntN(len(all))].cert.Raw, nil
}

var agreeing = sync.OnceValue(func() (out []*ecdh.PrivateKey) {
	for _, c := range []ecdh.Curve{ecdh.X25519(), ecdh.P256(), ecdh.P384()} {
		out = append(out, must(c.GenerateKey(crand.Reader)), must(c.GenerateKey(crand.Reader)))
	}
	return out
})

var sealOps = []goOp{
	{"signs", func(r *rand.Rand) ([]byte, []byte) {
		s, kind, xs := toSign(r)
		return parts(s.priv, xs, s.pub), []byte(kind)
	}, nil},
	{"verifies", func(r *rand.Rand) ([]byte, []byte) {
		s, kind, xs := toSign(r)
		sig := goSign(s, kind, xs)
		if r.IntN(3) == 0 {
			sig = damaged(r, sig, "\x00\x01\xff")
		}
		if r.IntN(6) == 0 {
			xs[r.IntN(len(xs))] ^= 1
		}
		if r.IntN(8) == 0 {
			kind = []string{"ss", "15", "ec", "ed"}[r.IntN(4)]
		}
		return parts(s.pub, xs, sig), []byte(kind)
	}, func(a, b []byte) ([]byte, bool) {
		p := unpart(a)
		ok := goVerifies(string(b), p[0], p[1], p[2])
		return []byte("fine"), ok
	}},
	{"shares", func(r *rand.Rand) ([]byte, []byte) {
		k, p := agreeing()[r.IntN(6)], agreeing()[r.IntN(6)]
		return parts(must(x509.MarshalPKCS8PrivateKey(k)), must(x509.MarshalPKIXPublicKey(p.PublicKey()))), nil
	}, func(a, _ []byte) ([]byte, bool) {
		p := unpart(a)
		k, q := must(x509.ParsePKCS8PrivateKey(p[0])), must(x509.ParsePKIXPublicKey(p[1]))
		if e, ok := k.(*ecdsa.PrivateKey); ok {
			k = must(e.ECDH())
		}
		if e, ok := q.(*ecdsa.PublicKey); ok {
			q = must(e.ECDH())
		}
		out, err := k.(*ecdh.PrivateKey).ECDH(q.(*ecdh.PublicKey))
		return out, err == nil
	}},
	{"hides", func(r *rand.Rand) ([]byte, []byte) {
		s := signers()[r.IntN(3)]
		return parts(s.pub, noise(r, 62), s.priv), nil
	}, nil},
	{"unhides", func(r *rand.Rand) ([]byte, []byte) {
		s := signers()[r.IntN(3)]
		hidden := must(rsa.EncryptOAEP(sha256.New(), crand.Reader, s.key.Public().(*rsa.PublicKey), noise(r, 62), nil))
		return parts(s.priv, damaged(r, hidden, "\x00\x01\xff")), nil
	}, func(a, _ []byte) ([]byte, bool) {
		p := unpart(a)
		out, err := rsa.DecryptOAEP(sha256.New(), nil, must(x509.ParsePKCS8PrivateKey(p[0])).(*rsa.PrivateKey), p[1], nil)
		return out, err == nil
	}},
	{"cert", certArgs, wantCert},
	{"cert?", func(r *rand.Rand) ([]byte, []byte) {
		a, _ := certArgs(r)
		return damaged(r, a, "\x00\x30\xff"), []byte("?")
	}, nil},
	{"chains", chainArgs, nil},
	{"certifies", func(r *rand.Rand) ([]byte, []byte) {
		f, s := certs(), signers()[1+r.IntN(6)]
		name := []string{"a.example.org", "10.0.0.1", "::1", "*.example.org", string(bytes.Repeat([]byte("long."), 20)) + "example.org"}[r.IntN(5)]
		b := []string{"a", "-"}[r.IntN(2)]
		if r.IntN(2) == 0 {
			return parts(s.pub, nil, s.priv, []byte(name)), []byte(b)
		}
		return parts(s.pub, f.root.cert.Raw, f.root.key.priv, []byte(name)), []byte(b)
	}, nil},
	{"moves", func(r *rand.Rand) ([]byte, []byte) {
		from := []string{"http://a.org", "https://a.org:81/", "http://a.org/b/c/d?q=1", "http://a.org/b/c/"}[r.IntN(4)]
		if r.IntN(3) == 0 {
			return []byte(from), []byte([]string{"https://b.org/x/../y?z#f", "//b.org", "//b.org:8/a", "?x=1", "", "mailto:x"}[r.IntN(6)])
		}
		// Go has its own idea of empty names, not RFC 3986's.
		to := some(r, 5, "/", "x", "..", ".", "/..", "/.", "/y", "?a", "z/")
		for bytes.Contains(to, []byte("//")) {
			to = bytes.ReplaceAll(to, []byte("//"), []byte("/"))
		}
		return []byte(from), to
	}, func(a, b []byte) ([]byte, bool) {
		to, err := url.Parse(string(b))
		if err != nil {
			return nil, false
		}
		u := must(url.Parse(string(a))).ResolveReference(to)
		if to.Scheme != "" {
			u = to // it is left as it is
		}
		u.Fragment = ""
		return []byte(u.String()), true
	}},
	{"asks", func(r *rand.Rand) ([]byte, []byte) {
		return parts([]byte([]string{"a.example.org", "10.0.0.1"}[r.IntN(2)]), signers()[1+r.IntN(6)].priv), nil
	}, nil},
	// What is there and cannot be read is Malformed, and not what is said of a
	// certificate that does not have it.
	{"answers", func(r *rand.Rand) ([]byte, []byte) {
		ca, host := certs().root.cert.Raw, certs().leaves[0].cert.Raw
		wrong := func(der []byte, from, to string) []byte {
			if bytes.Count(der, []byte(from)) != 1 {
				panic(from)
			}
			return bytes.Replace(der, []byte(from), []byte(to), 1)
		}
		all := [][2][]byte{
			{ca, []byte("ca\nEnd\n")},
			{host, []byte("-\na.example.org\n")},
			{wrong(host, "\x82\x0da.example.org", "\x30\x0da.example.org"), []byte("Malformed\n-\nMalformed\n")},
			{wrong(ca, "\x30\x03\x01\x01\xff", "\x30\x03\x04\x01\xff"), []byte("Malformed\n-\nEnd\n")},
			{wrong(ca, "\x04\x04\x03\x02\x02\x84", "\x04\x04\x05\x02\x02\x84"), []byte("Malformed\n-\nEnd\n")},
		}
		one := all[r.IntN(len(all))]
		return one[0], one[1]
	}, func(_, b []byte) ([]byte, bool) { return b, true }},
}

func init() {
	opsOf["seals"] = sealOps
	readsOf["signs"] = func(got, a, b []byte) string {
		if p := unpart(a); !goVerifies(string(b), p[2], p[1], got) {
			return "Go does not take the signature"
		}
		return ""
	}
	readsOf["hides"] = func(got, a, _ []byte) string {
		p := unpart(a)
		text, err := rsa.DecryptOAEP(sha256.New(), nil, must(x509.ParsePKCS8PrivateKey(p[2])).(*rsa.PrivateKey), got, nil)
		if err != nil || !bytes.Equal(text, p[1]) {
			return fmt.Sprintf("%q %v", text, err)
		}
		return ""
	}
	// Both take a certificate with other bytes in it. They differ on which are still
	// one, on how an odd name is written and on extensions that are wrong or in one of
	// version 1; not on the dates, the key and the number of what both read.
	readsOf["cert?"] = func(got, a, _ []byte) string {
		c, err := x509.ParseCertificate(a)
		if err != nil {
			return ""
		}
		dates := fmt.Appendf(nil, "%d\n%d\n", c.NotBefore.UnixMilli(), c.NotAfter.UnixMilli())
		key := fmt.Appendf(nil, "\n%s\n%s\n", c.RawSubjectPublicKeyInfo, c.SerialNumber.Bytes())
		if bytes.HasPrefix(got, dates) && bytes.Contains(got, key) {
			return ""
		}
		return fmt.Sprintf("%q, Go says %q and %q", got, dates, key)
	}
	readsOf["chains"] = func(got, a, _ []byte) string {
		fine, faults := goChain(a)
		if string(got) == "fine" == fine && (fine || faults[string(got)]) {
			return ""
		}
		p := unpart(a)
		return fmt.Sprintf("%s for %s at %s, Go says %v %v", got, p[2], p[3], fine, faults)
	}
	readsOf["certifies"] = readMade
	readsOf["asks"] = func(got, a, _ []byte) string {
		c, err := x509.ParseCertificateRequest(got)
		if err != nil || c.CheckSignature() != nil {
			return fmt.Sprint(err)
		}
		if name := string(unpart(a)[0]); c.Subject.CommonName != name || len(c.DNSNames)+len(c.IPAddresses) != 1 {
			return fmt.Sprint(c.Subject, c.DNSNames, c.IPAddresses)
		}
		return ""
	}
}

// readMade has Go check a certificate that Blaise made.
func readMade(got, a, b []byte) string {
	p := unpart(a)
	c, err := x509.ParseCertificate(got)
	if err != nil {
		return err.Error()
	}
	o := x509.VerifyOptions{Roots: x509.NewCertPool(), CurrentTime: time.Unix(1800000000, 0), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}
	o.Roots.AddCert(c)
	if len(p[1]) > 0 {
		o.Roots = x509.NewCertPool()
		o.Roots.AddCert(certs().root.cert)
	}
	if string(b) != "a" {
		o.DNSName = string(p[3])
		if o.DNSName[0] == '*' {
			o.DNSName = "any.example.org"
		}
		o.KeyUsages = nil
	}
	if _, err := c.Verify(o); err != nil {
		return err.Error()
	}
	if c.IsCA != (string(b) == "a") || !bytes.Equal(c.RawSubjectPublicKeyInfo, p[0]) {
		return "it is not what was asked for"
	}
	return ""
}
