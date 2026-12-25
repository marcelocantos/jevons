// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Android key attestation (docs/design/step-up.md, "Enrolment"). A device's
// step-up key is taken on the hardware's word, not the pad's: the key comes
// with a certificate chain that ends at a root Google publishes, and the
// key's own certificate says, in an extension the secure hardware writes,
// where the key lives and what it takes to use it. The service enrols a
// first key only when that says: made in the secure hardware for the
// challenge this service chose, signs and does nothing else, and every
// signature needs a biometric match with no PIN in its place.
//
// What this does not say is in the design note: it does not name the
// device, and it does not say the key dies when a fingerprint is added
// (that is the app's own setting; the attestation says which app made the
// key).

// stepUpKeyDescription is the extension's object identifier.
var stepUpKeyDescription = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11129, 2, 1, 17}

// The roots Google publishes for hardware key attestation, by the SHA-256
// of each root's SubjectPublicKeyInfo: the RSA root every device before
// 2026 chains to, the ECDSA P-384 root ("Key Attestation CA1") that
// replaces it, and the ML-DSA root ("PQC Key Attestation CA1"). Read on
// 2026-12-24 from https://android.googleapis.com/attestation/root, which is
// kept beside the tests (testdata/android-attestation-roots.json) and
// checked against these.
var stepUpGoogleRoots = []string{
	"feb2ea7551ee316ed4bb443c8293b884dbfdea40b603ee3e4f4a897e4580fbae",
	"3ee44512a1af2beb39c889490c60ea3f82e43f5d5a5532f5ab9419f676cd07ec",
	"448683040b314116a2de8d318812da1d14ee2102a661859d8a8750ab1e4234c1",
}

// Authorization tags of the extension (KeyMint's Tag, without its type).
const (
	attestPurpose        = 1
	attestAlgorithm      = 2
	attestKeySize        = 3
	attestCurve          = 10
	attestNoAuthRequired = 503
	attestUserAuthType   = 504
	attestAuthTimeout    = 505
	attestOrigin         = 702
	attestRootOfTrust    = 704
	attestApplicationID  = 709
)

// stepUpAttestPolicy is what an attestation must say to be taken.
type stepUpAttestPolicy struct {
	// roots are the SubjectPublicKeyInfo digests (hex) a chain may end at.
	roots []string
	// lab takes what an emulator can give: a key its software keystore
	// holds, under a root of the emulator's own. Never set by the service.
	lab bool
	// pkg and signers say which app may have made the key: its package
	// name and the SHA-256 (hex) of a certificate that signs it. Without
	// them no key is taken (outside the lab).
	pkg     string
	signers []string
	now     func() time.Time
	// status is Google's list of revoked attestation certificates
	// (stepup_revoked.go). Without one no chain is taken (outside the lab,
	// whose emulator chains are nobody's to revoke).
	status *stepUpStatusList
}

// stepUpAttested is what a taken attestation said.
type stepUpAttested struct {
	// Level is where the key is kept: strongbox, tee, or software (lab).
	Level   string
	Package string
	Signer  string
	// Serials are the chain's serial numbers as the revocation list may
	// write them, and Checked how that list stood when they were looked up.
	Serials []string
	Checked stepUpStatusState
}

// attestList is one of the extension's two authorization lists, by tag.
type attestList map[int][]byte

func parseAttestList(raw asn1.RawValue) (attestList, error) {
	if raw.Class != asn1.ClassUniversal || raw.Tag != asn1.TagSequence || !raw.IsCompound {
		return nil, errors.New("an authorization list is not a sequence")
	}
	list := attestList{}
	rest := raw.Bytes
	for len(rest) > 0 {
		var field asn1.RawValue
		var err error
		if rest, err = asn1.Unmarshal(rest, &field); err != nil {
			return nil, errors.New("an authorization list does not parse")
		}
		if field.Class != asn1.ClassContextSpecific || !field.IsCompound {
			return nil, errors.New("an authorization list holds something that is not a tagged field")
		}
		if _, twice := list[field.Tag]; twice {
			return nil, fmt.Errorf("authorization %d is given twice", field.Tag)
		}
		list[field.Tag] = field.Bytes
	}
	return list, nil
}

func (l attestList) has(tag int) bool { _, ok := l[tag]; return ok }

func (l attestList) number(tag int) (int64, bool, error) {
	raw, ok := l[tag]
	if !ok {
		return 0, false, nil
	}
	var n int64
	if rest, err := asn1.Unmarshal(raw, &n); err != nil || len(rest) != 0 {
		return 0, true, fmt.Errorf("authorization %d is not a number", tag)
	}
	return n, true, nil
}

func (l attestList) numbers(tag int) ([]int, bool, error) {
	raw, ok := l[tag]
	if !ok {
		return nil, false, nil
	}
	var ns []int
	if rest, err := asn1.UnmarshalWithParams(raw, &ns, "set"); err != nil || len(rest) != 0 {
		return nil, true, fmt.Errorf("authorization %d is not a set of numbers", tag)
	}
	return ns, true, nil
}

// verify says what the chain attests of publicKey (base64 of its DER
// SubjectPublicKeyInfo), or why it is not taken. chain is base64 DER
// certificates, the key's own first; challenge is what this service asked
// the key to be made for.
func (p stepUpAttestPolicy) verify(chain []string, publicKey, challenge string) (stepUpAttested, error) {
	var none stepUpAttested
	if challenge == "" {
		return none, errors.New("the Mac asked for no key")
	}
	if len(chain) < 2 || len(chain) > 8 {
		return none, errors.New("the proof is not a certificate chain")
	}
	certs := make([]*x509.Certificate, len(chain))
	for i, encoded := range chain {
		der, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(der) > 8192 {
			return none, errors.New("the proof holds something that is not a certificate")
		}
		if certs[i], err = x509.ParseCertificate(der); err != nil {
			return none, errors.New("the proof holds something that is not a certificate")
		}
	}
	leaf := certs[0]
	if base64.StdEncoding.EncodeToString(leaf.RawSubjectPublicKeyInfo) != publicKey {
		return none, errors.New("the proof is of another key")
	}
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	// Each certificate is signed by the next, and the last by itself. Only
	// the key's own certificate may hold the extension: an attested key
	// that signed a certificate of its own making, with an extension of its
	// own wording, is thereby refused.
	for i, c := range certs {
		issuer := c
		if i+1 < len(certs) {
			issuer = certs[i+1]
		}
		if err := issuer.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature); err != nil {
			return none, fmt.Errorf("certificate %d of the proof is not signed by the next", i+1)
		}
		if i > 0 {
			if now.Before(c.NotBefore) || now.After(c.NotAfter) {
				return none, fmt.Errorf("certificate %d of the proof is not valid now", i+1)
			}
			if slices.ContainsFunc(c.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(stepUpKeyDescription) }) {
				return none, errors.New("the proof was signed by an attested key, not by the hardware's own")
			}
			// An issuer is a certificate authority that may sign certificates,
			// by its own certificate's word: a key certified for anything else
			// (a leaf, a TLS key) does not vouch for another, whoever signed it.
			if !c.BasicConstraintsValid || !c.IsCA || c.KeyUsage&x509.KeyUsageCertSign == 0 {
				return none, fmt.Errorf("certificate %d of the proof is not one that may sign certificates", i+1)
			}
		}
	}
	root := sha256.Sum256(certs[len(certs)-1].RawSubjectPublicKeyInfo)
	if !p.lab && !slices.Contains(p.roots, hex.EncodeToString(root[:])) {
		return none, errors.New("the proof does not end at a root Google publishes for hardware keys")
	}
	// No certificate of the chain, the key's own or an issuer's, is one
	// Google has revoked or suspended. A chain that cannot be checked is
	// refused.
	var serials []string
	var checked stepUpStatusState
	if !p.lab {
		for _, c := range certs {
			serials = append(serials, stepUpSerials(c)...)
		}
		why, state, err := p.status.revoked(serials)
		if err != nil {
			return none, err
		}
		if why != "" {
			return none, errors.New(why)
		}
		if state.Expired {
			// A list nobody has been able to refresh for a month has not
			// said whether this chain was revoked since. Keys already taken
			// stay; a new one waits for a newer list.
			return none, fmt.Errorf("the Mac's copy of Google's list of revoked hardware keys was fetched on %s, over 30 days ago, and the Mac has not been able to fetch a newer one (%s), "+
				"so it cannot vouch for a new key; it is taken when the list can be fetched again",
				state.Fetched.Format("2 January 2006"), state.Failed)
		}
		checked = state
	}
	var extension []byte
	for _, e := range leaf.Extensions {
		if e.Id.Equal(stepUpKeyDescription) {
			if extension != nil {
				return none, errors.New("the proof describes the key twice")
			}
			extension = e.Value
		}
	}
	if extension == nil {
		return none, errors.New("the proof does not describe the key")
	}
	var d struct {
		AttestationVersion       int
		AttestationSecurityLevel asn1.Enumerated
		KeyMintVersion           int
		KeyMintSecurityLevel     asn1.Enumerated
		Challenge                []byte
		UniqueID                 []byte
		Software                 asn1.RawValue
		Hardware                 asn1.RawValue
	}
	if rest, err := asn1.Unmarshal(extension, &d); err != nil || len(rest) != 0 {
		return none, errors.New("the proof's description of the key does not parse")
	}
	software, err := parseAttestList(d.Software)
	if err != nil {
		return none, err
	}
	hardware, err := parseAttestList(d.Hardware)
	if err != nil {
		return none, err
	}
	if !bytes.Equal(d.Challenge, []byte(challenge)) {
		return none, errors.New("the key was not made for what this Mac asked")
	}
	level := func(l asn1.Enumerated) string {
		switch l {
		case 1:
			return "tee"
		case 2:
			return "strongbox"
		}
		return "software"
	}
	out := stepUpAttested{Level: level(d.KeyMintSecurityLevel), Serials: serials, Checked: checked}
	if level(d.AttestationSecurityLevel) == "software" || out.Level == "software" {
		if !p.lab {
			return none, errors.New("the key is not kept in the device's secure hardware")
		}
		out.Level = "software"
	}
	// What the key takes to use is what the secure hardware enforces. A lab
	// key's hardware is software, which lists it under either.
	enforced := hardware
	if p.lab {
		enforced = attestList{}
		for tag, v := range software {
			enforced[tag] = v
		}
		for tag, v := range hardware {
			enforced[tag] = v
		}
	}
	purposes, _, err := enforced.numbers(attestPurpose)
	if err != nil {
		return none, err
	}
	// 2 signs, 3 verifies. Anything else (decrypt, agree, attest) is not a
	// step-up key.
	if !slices.Contains(purposes, 2) || slices.ContainsFunc(purposes, func(n int) bool { return n != 2 && n != 3 }) {
		return none, errors.New("the key does more than sign")
	}
	if n, ok, err := enforced.number(attestAlgorithm); err != nil || !ok || n != 3 {
		return none, errors.New("the key is not an elliptic-curve key")
	}
	curve, hasCurve, err := enforced.number(attestCurve)
	if err != nil {
		return none, err
	}
	size, hasSize, err := enforced.number(attestKeySize)
	if err != nil {
		return none, err
	}
	if hasCurve && curve != 1 || hasSize && size != 256 || !hasCurve && !hasSize {
		return none, errors.New("the key is not a P-256 key")
	}
	if n, ok, err := enforced.number(attestOrigin); err != nil || !ok || n != 0 {
		return none, errors.New("the key was not made inside the secure hardware")
	}
	// A biometric match for every signature: authentication is required
	// (no noAuthRequired anywhere), by a biometric (bit 2) and not by the
	// PIN, pattern or password (bit 1), with no time window in which a
	// match stands for later signatures (no authTimeout anywhere).
	if software.has(attestNoAuthRequired) || hardware.has(attestNoAuthRequired) {
		return none, errors.New("the key signs without a fingerprint")
	}
	auth, ok, err := enforced.number(attestUserAuthType)
	if err != nil {
		return none, err
	}
	if !ok || auth&2 == 0 {
		return none, errors.New("the key does not need a fingerprint or face to sign")
	}
	if auth&1 != 0 {
		return none, errors.New("the key signs with the device's PIN or password in a fingerprint's place")
	}
	if software.has(attestAuthTimeout) || hardware.has(attestAuthTimeout) {
		return none, errors.New("one fingerprint match lets the key sign more than once")
	}
	if !p.lab {
		var trust struct {
			VerifiedBootKey   []byte
			DeviceLocked      bool
			VerifiedBootState asn1.Enumerated
			VerifiedBootHash  []byte `asn1:"optional"`
		}
		raw, ok := hardware[attestRootOfTrust]
		if !ok {
			return none, errors.New("the proof does not say how the device started")
		}
		if rest, err := asn1.Unmarshal(raw, &trust); err != nil || len(rest) != 0 {
			return none, errors.New("the proof's account of how the device started does not parse")
		}
		if trust.VerifiedBootState != 0 || !trust.DeviceLocked {
			return none, errors.New("the device's bootloader is unlocked or its system is not the maker's")
		}
	}
	// Which app made the key. The system writes this, so it is as good as
	// the system: that is what the boot state above is for.
	raw, ok := software[attestApplicationID]
	if !ok {
		raw, ok = hardware[attestApplicationID]
	}
	if ok {
		var octets []byte
		var id struct {
			Packages []struct {
				Name    []byte
				Version int64
			} `asn1:"set"`
			Digests [][]byte `asn1:"set"`
		}
		if rest, err := asn1.Unmarshal(raw, &octets); err != nil || len(rest) != 0 {
			return none, errors.New("the proof's account of the app does not parse")
		}
		if rest, err := asn1.Unmarshal(octets, &id); err != nil || len(rest) != 0 {
			return none, errors.New("the proof's account of the app does not parse")
		}
		if len(id.Packages) != 1 {
			return none, errors.New("the key was made by an app that shares its identity with others")
		}
		out.Package = string(id.Packages[0].Name)
		for _, digest := range id.Digests {
			signer := hex.EncodeToString(digest)
			if out.Signer == "" || slices.Contains(p.signers, signer) {
				out.Signer = signer
			}
		}
	}
	if !p.lab || p.pkg != "" {
		if p.pkg == "" || len(p.signers) == 0 {
			return none, errors.New("the Mac is not told which app's keys to trust (step_up_app in jevons.json)")
		}
		if out.Package != p.pkg {
			return none, errors.New("the key was made by another app")
		}
		if !slices.Contains(p.signers, out.Signer) {
			return none, errors.New("the app that made the key is not signed by a key this Mac trusts")
		}
	}
	return out, nil
}

// stepUpSigner reads one signer digest as jevons.json may spell it: hex,
// with or without colons, in either case.
func stepUpSigner(s string) (string, bool) {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if !stepUpDigest.MatchString(s) {
		return "", false
	}
	return s, true
}
