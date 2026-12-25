// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// attestCA stands for the hardware's certificate authority: a root and the
// key under it that signs a device's key certificates, as a device's
// attestation key does.
type attestCA struct {
	root, batch       *x509.Certificate
	rootKey, batchKey *ecdsa.PrivateKey
}

const (
	attestTestPackage = "com.canticode.jevons"
	attestTestSigner  = "5a11ed0f5a11ed0f5a11ed0f5a11ed0f5a11ed0f5a11ed0f5a11ed0f5a11ed0f"
)

var testAttestCA = sync.OnceValue(func() *attestCA {
	ca := &attestCA{}
	ca.rootKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca.batchKey, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca.root = attestCert(&x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test attestation root"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, &ca.rootKey.PublicKey, ca.rootKey)
	ca.batch = attestCert(&x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "test attestation batch"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, ca.root, &ca.batchKey.PublicKey, ca.rootKey)
	return ca
})

func attestCert(template, parent *x509.Certificate, public *ecdsa.PublicKey, signer *ecdsa.PrivateKey) *x509.Certificate {
	template.NotBefore, template.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
	if parent == nil {
		parent = template
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, signer)
	if err != nil {
		panic(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	return cert
}

// testAttestPolicy is the service's policy with the test root in Google's
// place.
func testAttestPolicy() stepUpAttestPolicy {
	root := sha256.Sum256(testAttestCA().root.RawSubjectPublicKeyInfo)
	return stepUpAttestPolicy{roots: []string{hex.EncodeToString(root[:])}, pkg: attestTestPackage, signers: []string{attestTestSigner}, status: testStatusList()}
}

// testStatusList is a revocation list with a fresh copy that names nobody
// but the serials given.
func testStatusList(revoked ...string) *stepUpStatusList {
	entries := map[string]stepUpStatusEntry{}
	for _, serial := range revoked {
		entries[serial] = stepUpStatusEntry{Status: "REVOKED", Reason: "KEY_COMPROMISE"}
	}
	return &stepUpStatusList{now: time.Now, have: true, copy: stepUpStatusCopy{Fetched: time.Now().UnixMilli(), Entries: entries}}
}

// attestKey is what a key's attestation says, as a test words it. The zero
// value plus a challenge is a good step-up key in a phone's TEE.
type attestKey struct {
	challenge string
	// levels are the attestation's and the keystore's (1 TEE, 2 StrongBox,
	// 0 software); nil is TEE for both.
	levels []int
	// hardware and software replace or add authorizations by tag (nil
	// removes one).
	hardware, software map[int]any
	// signedBy signs the key's certificate in the batch key's place, under
	// issuer.
	signedBy *ecdsa.PrivateKey
	issuer   *x509.Certificate
	// noExtension leaves the description out.
	noExtension bool
	// serial is the key's own certificate's serial number; 0 is 1.
	serial int64
}

func attestTagged(tag int, value any) []byte {
	var inner []byte
	var err error
	switch v := value.(type) {
	case []int:
		inner, err = asn1.MarshalWithParams(v, "set")
	case nil:
		inner, err = asn1.Marshal(asn1.NullRawValue)
	default:
		inner, err = asn1.Marshal(v)
	}
	if err != nil {
		panic(err)
	}
	out, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: true, Bytes: inner})
	if err != nil {
		panic(err)
	}
	return out
}

func attestListOf(base, over map[int]any) asn1.RawValue {
	all := map[int]any{}
	for tag, v := range base {
		all[tag] = v
	}
	for tag, v := range over {
		if v == attestAbsent {
			delete(all, tag)
		} else {
			all[tag] = v
		}
	}
	tags := make([]int, 0, len(all))
	for tag := range all {
		tags = append(tags, tag)
	}
	slices.Sort(tags)
	var body []byte
	for _, tag := range tags {
		body = append(body, attestTagged(tag, all[tag])...)
	}
	return asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: body}
}

// attestAbsent removes an authorization a good key has.
var attestAbsent any = struct{ absent bool }{true}

type attestRootOfTrustValue struct {
	VerifiedBootKey   []byte
	DeviceLocked      bool
	VerifiedBootState asn1.Enumerated
	VerifiedBootHash  []byte
}

func attestApp(pkg string, signers ...string) []byte {
	type info struct {
		Name    []byte
		Version int64
	}
	var id struct {
		Packages []info   `asn1:"set"`
		Digests  [][]byte `asn1:"set"`
	}
	id.Packages = []info{{Name: []byte(pkg), Version: 42}}
	for _, s := range signers {
		digest, _ := hex.DecodeString(s)
		id.Digests = append(id.Digests, digest)
	}
	der, err := asn1.Marshal(id)
	if err != nil {
		panic(err)
	}
	return der
}

// offer is the finger's key as its host presents it, with the chain the
// hardware would give for what k says.
func (f *stepUpFinger) offer(k attestKey) stepUpOffer {
	ca := testAttestCA()
	levels := k.levels
	if levels == nil {
		levels = []int{1, 1}
	}
	description := struct {
		AttestationVersion       int
		AttestationSecurityLevel asn1.Enumerated
		KeyMintVersion           int
		KeyMintSecurityLevel     asn1.Enumerated
		Challenge                []byte
		UniqueID                 []byte
		Software                 asn1.RawValue
		Hardware                 asn1.RawValue
	}{
		AttestationVersion: 300, AttestationSecurityLevel: asn1.Enumerated(levels[0]), KeyMintVersion: 300, KeyMintSecurityLevel: asn1.Enumerated(levels[1]),
		Challenge: []byte(k.challenge), UniqueID: []byte{},
		Software: attestListOf(map[int]any{701: int64(1_800_000_000_000), attestApplicationID: attestApp(attestTestPackage, attestTestSigner)}, k.software),
		Hardware: attestListOf(map[int]any{
			attestPurpose: []int{2}, attestAlgorithm: 3, attestKeySize: 256, 5: []int{4}, attestCurve: 1,
			attestUserAuthType: 2, attestOrigin: 0,
			attestRootOfTrust: attestRootOfTrustValue{VerifiedBootKey: make([]byte, 32), DeviceLocked: true, VerifiedBootState: 0, VerifiedBootHash: make([]byte, 32)},
			705:               14, 706: 202612,
		}, k.hardware),
	}
	extension, err := asn1.Marshal(description)
	if err != nil {
		panic(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(max(k.serial, 1)), Subject: pkix.Name{CommonName: "Android Keystore Key"}}
	if !k.noExtension {
		template.ExtraExtensions = []pkix.Extension{{Id: stepUpKeyDescription, Value: extension}}
	}
	signer, issuer := ca.batchKey, ca.batch
	if k.signedBy != nil {
		signer, issuer = k.signedBy, k.issuer
	}
	leaf := attestCert(template, issuer, &f.key.PublicKey, signer)
	chain := []string{base64.StdEncoding.EncodeToString(leaf.Raw)}
	if issuer != ca.batch {
		chain = append(chain, base64.StdEncoding.EncodeToString(issuer.Raw))
	}
	if issuer != ca.root {
		chain = append(chain, base64.StdEncoding.EncodeToString(ca.batch.Raw))
	}
	chain = append(chain, base64.StdEncoding.EncodeToString(ca.root.Raw))
	return stepUpOffer{PublicKey: f.public, Challenge: k.challenge, Attestation: chain, Platform: "android"}
}

// bare is the finger's key with no proof, as an iPhone or iPad presents it.
func (f *stepUpFinger) bare() stepUpOffer {
	return stepUpOffer{PublicKey: f.public, Platform: "ios"}
}

// A first key is taken only on what the device's secure hardware says of
// it. Each line here is a key some software could make and present; none
// is a key that needs the owner's fingerprint in a phone's hardware.
func TestAnAttestationMustSayTheKeyNeedsAFingerprintInHardware(t *testing.T) {
	p := testAttestPolicy()
	finger := newStepUpFinger(t)
	const ask = "what-this-mac-asked"
	good := finger.offer(attestKey{challenge: ask})
	got, err := p.verify(good.Attestation, finger.public, ask)
	if err != nil || got.Level != "tee" || got.Package != attestTestPackage || got.Signer != attestTestSigner {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := p.verify(finger.offer(attestKey{challenge: ask, levels: []int{2, 2}}).Attestation, finger.public, ask); err != nil || got.Level != "strongbox" {
		t.Fatalf("StrongBox: %+v %v", got, err)
	}
	// A purpose of sign and verify is a key that signs.
	if _, err := p.verify(finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestPurpose: []int{2, 3}}}).Attestation, finger.public, ask); err != nil {
		t.Fatalf("sign and verify: %v", err)
	}

	ca := testAttestCA()
	// A key anyone can make: its own root.
	strangerKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	stranger := attestCert(&x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "my own root"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign},
		nil, &strangerKey.PublicKey, strangerKey)
	// A real attested key with no fingerprint on it, as any app on any
	// phone can make, which then signs a certificate of its own wording.
	loose := newStepUpFinger(t)
	looseOffer := loose.offer(attestKey{challenge: "anything", hardware: map[int]any{attestUserAuthType: attestAbsent, attestNoAuthRequired: nil}})
	looseDER, _ := base64.StdEncoding.DecodeString(looseOffer.Attestation[0])
	looseCert, _ := x509.ParseCertificate(looseDER)
	forged := finger.offer(attestKey{challenge: ask, signedBy: loose.key, issuer: looseCert})

	// Certificates the batch key did sign, for keys that may not sign
	// certificates themselves: not a certificate authority, and one with no
	// leave to sign certificates.
	under := func(template *x509.Certificate) (*ecdsa.PrivateKey, *x509.Certificate) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template.SerialNumber, template.Subject = big.NewInt(77), pkix.Name{CommonName: "Signed by the batch key"}
		return key, attestCert(template, ca.batch, &key.PublicKey, ca.batchKey)
	}
	plainKey, plain := under(&x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature})
	notCAKey, notCA := under(&x509.Certificate{KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true})
	noSignKey, noSign := under(&x509.Certificate{KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true})

	other := newStepUpFinger(t)
	for name, try := range map[string]struct {
		offer stepUpOffer
		why   string
	}{
		"another challenge":                     {finger.offer(attestKey{challenge: "what-someone-else-asked"}), "not made for what this Mac asked"},
		"no challenge":                          {finger.offer(attestKey{}), "not made for what this Mac asked"},
		"a software key":                        {finger.offer(attestKey{challenge: ask, levels: []int{0, 0}}), "not kept in the device's secure hardware"},
		"attested by software":                  {finger.offer(attestKey{challenge: ask, levels: []int{0, 1}}), "not kept in the device's secure hardware"},
		"a software keystore":                   {finger.offer(attestKey{challenge: ask, levels: []int{1, 0}}), "not kept in the device's secure hardware"},
		"no authentication":                     {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestNoAuthRequired: nil}}), "signs without a fingerprint"},
		"no authentication, said in software":   {finger.offer(attestKey{challenge: ask, software: map[int]any{attestNoAuthRequired: nil}}), "signs without a fingerprint"},
		"no authentication type":                {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestUserAuthType: attestAbsent}}), "does not need a fingerprint"},
		"the PIN alone":                         {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestUserAuthType: 1}}), "does not need a fingerprint"},
		"a fingerprint or the PIN":              {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestUserAuthType: 3}}), "PIN or password in a fingerprint's place"},
		"any authenticator":                     {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestUserAuthType: int64(0xFFFFFFFF)}}), "PIN or password in a fingerprint's place"},
		"the fingerprint only said in software": {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestUserAuthType: attestAbsent}, software: map[int]any{attestUserAuthType: 2}}), "does not need a fingerprint"},
		"a time window":                         {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestAuthTimeout: 30}}), "more than once"},
		"a time window of zero":                 {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestAuthTimeout: 0}}), "more than once"},
		"it also decrypts":                      {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestPurpose: []int{1, 2}}}), "does more than sign"},
		"it also attests":                       {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestPurpose: []int{2, 7}}}), "does more than sign"},
		"it does not sign":                      {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestPurpose: []int{3}}}), "does more than sign"},
		"no purpose":                            {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestPurpose: attestAbsent}}), "does more than sign"},
		"an RSA key":                            {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestAlgorithm: 1}}), "not an elliptic-curve key"},
		"another curve":                         {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestCurve: 2}}), "not a P-256 key"},
		"an imported key":                       {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestOrigin: 2}}), "not made inside the secure hardware"},
		"no origin":                             {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestOrigin: attestAbsent}}), "not made inside the secure hardware"},
		"an unlocked bootloader":                {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestRootOfTrust: attestRootOfTrustValue{DeviceLocked: false, VerifiedBootState: 0}}}), "bootloader is unlocked"},
		"a system of someone's own":             {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestRootOfTrust: attestRootOfTrustValue{DeviceLocked: true, VerifiedBootState: 1}}}), "bootloader is unlocked"},
		"no account of the start":               {finger.offer(attestKey{challenge: ask, hardware: map[int]any{attestRootOfTrust: attestAbsent}}), "does not say how the device started"},
		"another app":                           {finger.offer(attestKey{challenge: ask, software: map[int]any{attestApplicationID: attestApp("com.example.other", attestTestSigner)}}), "made by another app"},
		"the app signed by another":             {finger.offer(attestKey{challenge: ask, software: map[int]any{attestApplicationID: attestApp(attestTestPackage, strings.Repeat("ab", 32))}}), "not signed by a key this Mac trusts"},
		"no app":                                {finger.offer(attestKey{challenge: ask, software: map[int]any{attestApplicationID: attestAbsent}}), "made by another app"},
		"no description":                        {finger.offer(attestKey{challenge: ask, noExtension: true}), "does not describe the key"},
		"another key's proof":                   {stepUpOffer{PublicKey: finger.public, Attestation: other.offer(attestKey{challenge: ask}).Attestation}, "of another key"},
		"a root of its own":                     {finger.offer(attestKey{challenge: ask, signedBy: strangerKey, issuer: stranger}), "not signed by the next"},
		"signed by an attested key":             {forged, "signed by an attested key"},
		"signed by a key that is no authority":  {finger.offer(attestKey{challenge: ask, signedBy: plainKey, issuer: plain}), "not one that may sign certificates"},
		"signed by a key marked not a CA":       {finger.offer(attestKey{challenge: ask, signedBy: notCAKey, issuer: notCA}), "not one that may sign certificates"},
		"signed by a CA with no leave to sign":  {finger.offer(attestKey{challenge: ask, signedBy: noSignKey, issuer: noSign}), "not one that may sign certificates"},
		"the key's certificate only":            {stepUpOffer{PublicKey: finger.public, Attestation: good.Attestation[:1]}, "not a certificate chain"},
		"not certificates":                      {stepUpOffer{PublicKey: finger.public, Attestation: []string{"bm90", "YSBjZXJ0"}}, "not a certificate"},
	} {
		_, err := p.verify(try.offer.Attestation, try.offer.PublicKey, ask)
		if err == nil || !strings.Contains(err.Error(), try.why) {
			t.Errorf("%s: %v (want %q)", name, err, try.why)
		}
	}
	// A whole chain under a root of its own making is a chain, and is not
	// Google's.
	own := &attestCA{rootKey: strangerKey, root: stranger}
	leaf := attestCert(&x509.Certificate{SerialNumber: big.NewInt(1), ExtraExtensions: []pkix.Extension{{Id: stepUpKeyDescription, Value: mustExtension(t, good)}}},
		own.root, &finger.key.PublicKey, own.rootKey)
	chain := []string{base64.StdEncoding.EncodeToString(leaf.Raw), base64.StdEncoding.EncodeToString(own.root.Raw)}
	if _, err := p.verify(chain, finger.public, ask); err == nil || !strings.Contains(err.Error(), "root Google publishes") {
		t.Errorf("a root of its own: %v", err)
	}
	// The lab takes that chain (an emulator's is one), and a software key,
	// and still nothing that signs without a fingerprint.
	lab := stepUpAttestPolicy{lab: true}
	if got, err := lab.verify(chain, finger.public, ask); err != nil || got.Level != "tee" {
		t.Errorf("the lab: %+v %v", got, err)
	}
	if got, err := lab.verify(finger.offer(attestKey{challenge: ask, levels: []int{0, 0}, hardware: map[int]any{attestUserAuthType: attestAbsent, attestPurpose: attestAbsent, attestAlgorithm: attestAbsent, attestCurve: attestAbsent, attestKeySize: attestAbsent, attestOrigin: attestAbsent, attestRootOfTrust: attestAbsent},
		software: map[int]any{attestUserAuthType: 2, attestPurpose: []int{2}, attestAlgorithm: 3, attestCurve: 1, attestOrigin: 0}}).Attestation, finger.public, ask); err != nil || got.Level != "software" {
		t.Errorf("the lab's software key: %+v %v", got, err)
	}
	for name, k := range map[string]attestKey{
		"no authentication": {challenge: ask, levels: []int{0, 0}, hardware: map[int]any{attestNoAuthRequired: nil}},
		"the PIN":           {challenge: ask, levels: []int{0, 0}, hardware: map[int]any{attestUserAuthType: 3}},
		"another challenge": {challenge: "other", levels: []int{0, 0}},
	} {
		if _, err := lab.verify(finger.offer(k).Attestation, finger.public, ask); err == nil {
			t.Errorf("the lab took %s", name)
		}
	}
	// The service is never the lab, and trusts no app it is not told of.
	if _, err := (stepUpAttestPolicy{roots: p.roots, status: p.status}).verify(good.Attestation, finger.public, ask); err == nil || !strings.Contains(err.Error(), "step_up_app") {
		t.Errorf("no app configured: %v", err)
	}
	_ = ca
}

func mustExtension(t *testing.T, o stepUpOffer) []byte {
	t.Helper()
	der, _ := base64.StdEncoding.DecodeString(o.Attestation[0])
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range cert.Extensions {
		if e.Id.Equal(stepUpKeyDescription) {
			return e.Value
		}
	}
	t.Fatal("no extension")
	return nil
}

// The pinned roots are the ones Google publishes: the file is Google's
// answer, kept as it was read; every root in it is pinned, and nothing else
// is.
func TestThePinnedRootsAreGooglesPublishedRoots(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "android-attestation-roots.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pems []string
	if err := json.Unmarshal(data, &pems); err != nil {
		t.Fatal(err)
	}
	var published []string
	for _, text := range pems {
		block, _ := pem.Decode([]byte(text))
		if block == nil {
			t.Fatal("not a certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
			t.Fatalf("a published root does not sign itself: %v", err)
		}
		sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
		published = append(published, hex.EncodeToString(sum[:]))
	}
	slices.Sort(published)
	pinned := slices.Sorted(slices.Values(stepUpGoogleRoots))
	if len(published) < 3 || !slices.Equal(published, pinned) {
		t.Fatalf("published %v, pinned %v", published, pinned)
	}
	if book, _ := openStepUpBook("", func(string) bool { return true }, func(string) string { return "" }); book.policy.lab || !slices.Equal(book.policy.roots, stepUpGoogleRoots) {
		t.Fatalf("the service's policy: %+v", book.policy)
	}
}
