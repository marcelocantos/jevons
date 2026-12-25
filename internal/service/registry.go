// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A configuration root must be chosen explicitly. It is never inferred
// from the account running the process. Pairing never implies chat access.
type Registry struct{ Root string }

type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Chat bool   `json:"chat"`
	// Node is the tailnet node a device paired from without a code.
	Node string `json:"node,omitempty"`
}
type devices struct {
	Issued   string
	Expires  time.Time
	Attempts int
	Paired   map[string]Device
	// Expect holds the open tailnet pairing windows, by node (tailnet.go).
	Expect map[string]window `json:",omitempty"`
	// Wrong counts wrong guesses at the live code by caller: one caller can
	// spend only its own few, not the code everyone else is waiting on.
	Wrong map[string]int `json:",omitempty"`
	// For binds the live code to one allow-listed tailnet node, as when the
	// Mac delivers it to one of the owner's devices. Only a request that
	// Tailscale's own proxy forwards from that node redeems it, and that
	// device gets chat and the node's one session. The right code from
	// anywhere else has leaked: it is withdrawn. A code that is not bound
	// pairs without chat.
	For string `json:",omitempty"`
	// Replaces is the session a bound code's device takes over.
	Replaces string `json:",omitempty"`
	// IssuedAt is when the live (or last) code was issued; Redeemed is
	// when the last code was used. Used says the last code issued was
	// redeemed, and UsedFor the node it was bound to (set on redemption,
	// not compared by clock).
	IssuedAt time.Time `json:",omitzero"`
	Used     bool      `json:",omitempty"`
	UsedFor  string    `json:",omitempty"`
	Redeemed time.Time `json:",omitzero"`
}

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func privateRoot(root string) error {
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || !filepath.IsAbs(root) {
		return errors.New("choose a private, absolute Jevons directory (0700)")
	}
	return nil
}
func save(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(b); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Whole-file state is small. History that grows with a conversation is a
// journal instead, which has no total limit.
const privateFileMax = 4 << 20

func readPrivate(path string, out any) error {
	b, err := readPrivateFile(path, privateFileMax)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, out) != nil {
		return errors.New("invalid Jevons file")
	}
	return nil
}

// readPrivateFile reads a regular file only its owner can read. A limit of
// zero reads it whatever its size.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || (limit > 0 && fi.Size() > limit) {
		return nil, errors.New("expected a private Jevons file")
	}
	return os.ReadFile(path)
}

// readShared reads JSON kept outside the private directory, such as the
// topics file an agent maintains. It holds no secret, so others may read it,
// but what it says is acted on (Open on Mac runs the commands in it): only
// the owner may have written it. It must be a regular file of this user's,
// in a directory of this user's, neither of them writable by anyone else.
//
// The file is opened once, without following a link (or blocking on a pipe),
// and the checks are of the file that was opened (fstat), so it cannot be
// swapped between the check and the read.
func readShared(path string, out any) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return errors.New("expected a regular topics file")
		}
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() > privateFileMax {
		return errors.New("expected a regular topics file")
	}
	if !ownedNotShared(fi) {
		return errors.New("the topics file must be the owner's, and writable by no one else")
	}
	if di, err := os.Stat(filepath.Dir(path)); err != nil || !ownedNotShared(di) {
		return errors.New("the topics file's folder must be the owner's, and writable by no one else")
	}
	b, err := io.ReadAll(io.LimitReader(f, privateFileMax+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > privateFileMax {
		return errors.New("expected a regular topics file")
	}
	if json.Unmarshal(b, out) != nil {
		return errors.New("invalid topics file")
	}
	return nil
}

// ownedNotShared says the file is this user's and no one else may write it.
func ownedNotShared(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid()) && fi.Mode().Perm()&0o022 == 0
}

func (r Registry) access(write bool, fn func(*devices) error) error {
	if err := privateRoot(r.Root); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(r.Root, "devices.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	state := devices{Paired: map[string]Device{}}
	path := filepath.Join(r.Root, "devices.json")
	if err = readPrivate(path, &state); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		// No registry is an empty one only on a fresh install. Beside a
		// device's files it is a registry that was lost: reading it as empty
		// would have the sweep tombstone every device and delete its
		// conversation and settings, and the next write would replace it.
		if kept, derr := deviceFilesIn(r.Root); derr != nil {
			return fmt.Errorf("%w: devices.json is missing and %s could not be listed: %v", errRegistryUnread, r.Root, derr)
		} else if kept != "" {
			return fmt.Errorf("%w: devices.json is missing but a device's file (%s) is there: restore devices.json from a backup, or, to start afresh, stop the Jevons service first and then delete the device files in %s (chat-*.db with its -wal and -shm files, and device-*.json)", errRegistryUnread, kept, r.Root)
		}
	}
	if state.Paired == nil {
		return errors.New("invalid device registry")
	}
	if err = fn(&state); err != nil {
		return err
	}
	if write {
		return save(path, state)
	}
	return nil
}

// Issue makes a one-use, five-minute code. Given a node (and optionally the
// session its device replaces), the code is bound to that node, which must
// be on the allow-list now (see For).
func (r Registry) Issue(bind ...string) (string, error) {
	code := rand.Text()[:10]
	err := r.access(true, func(d *devices) error {
		if d.Issued != "" && time.Now().Before(d.Expires) {
			return errors.New("a pairing code is still active")
		}
		node, replaces := "", ""
		if len(bind) > 0 {
			node = bind[0]
			if node == "" {
				return errors.New("a bound code needs a node")
			}
			if len(bind) > 1 {
				replaces = bind[1]
			}
			if _, err := r.allowed(node); err != nil {
				return err
			}
			// The session replaced must be paired still, and not from
			// another node: a revoke that lands first wins.
			if replaces != "" && !slices.ContainsFunc(mapsValues(d.Paired), func(dev Device) bool {
				return dev.ID == replaces && (dev.Node == "" || dev.Node == node)
			}) {
				return errors.New("the session to replace is not paired, or is from another node")
			}
		}
		clearCode(d)
		d.Issued = digest(code)
		d.Expires = time.Now().Add(5 * time.Minute)
		d.IssuedAt = time.Now()
		d.Used, d.UsedFor = false, ""
		d.For, d.Replaces = node, replaces
		return nil
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// Withdraw cancels the active pairing code, if any. Given a node, only a
// code bound to that node is withdrawn, so one flow never cancels another's.
func (r Registry) Withdraw(node ...string) error {
	if len(node) > 0 && node[0] == "" {
		return errors.New("withdraw for which node?")
	}
	return r.access(true, func(d *devices) error {
		if len(node) == 0 || d.For == node[0] {
			clearCode(d)
		}
		return nil
	})
}

// WithdrawCode cancels the live code only if it is this one, so a flow
// can never cancel a code that another issued after its own ended.
func (r Registry) WithdrawCode(code string) error {
	return r.access(true, func(d *devices) error {
		if d.Issued != "" && subtle.ConstantTimeCompare([]byte(d.Issued), []byte(digest(code))) == 1 {
			clearCode(d)
		}
		return nil
	})
}

func mapsValues[K comparable, V any](m map[K]V) []V {
	out := make([]V, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// clearCode ends the live code and everything bound to it.
func clearCode(d *devices) {
	d.Issued, d.For, d.Replaces = "", "", ""
	d.Attempts, d.Wrong = 0, nil
}

// allowed reports the allow-list entry for node, read afresh from
// jevons.json (callers hold the registry lock, so a revoke is seen).
func (r Registry) allowed(node string) (TailnetPairing, error) {
	var current Config
	if err := readPrivate(filepath.Join(r.Root, "jevons.json"), &current); err != nil {
		return TailnetPairing{}, err
	}
	allow := current.TailnetPairing
	if allow.User == "" || node == "" || !slices.Contains(allow.Nodes, node) {
		return allow, errNotAllowed
	}
	return allow, nil
}

var (
	errCode    = errors.New("invalid code")
	errExpired = errors.New("no code is active: it expired or was used")
	// errBound: the live code is bound to a node and the request was not
	// checked for one; the caller asks again.
	errBound  = errors.New("the code is bound to a tailnet node")
	errLeaked = errors.New("the right code from the wrong place: withdrawn")
)

// Wrong guesses: a caller may make this many at one code, and all callers
// together this many before the code is withdrawn. The code has 50 bits, so
// neither number helps anyone guess it.
const (
	wrongPerCaller = 3
	wrongInAll     = 20
)

func (r Registry) redeem(code, name string, from ...string) (Device, string, error) {
	return r.redeemFrom(code, name, strings.Join(from, ""), false, nil)
}

// redeemFrom redeems a code. checked says whether the request's tailnet
// identity was looked up; peer is that identity, or nil if it has none.
func (r Registry) redeemFrom(code, name, caller string, checked bool, peer *tailnetPeer) (Device, string, error) {
	var dev Device
	var token string
	leaked := false
	err := r.access(true, func(d *devices) error {
		if d.Issued == "" || !time.Now().Before(d.Expires) {
			return errExpired
		}
		if d.Wrong[caller] >= wrongPerCaller {
			return nil
		}
		code = strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(code))
		if subtle.ConstantTimeCompare([]byte(d.Issued), []byte(digest(code))) != 1 {
			if d.Wrong == nil {
				d.Wrong = map[string]int{}
			}
			d.Wrong[caller]++
			d.Attempts++
			if d.Attempts >= wrongInAll {
				clearCode(d)
			}
			return nil
		}
		node, replaces := d.For, d.Replaces
		if node != "" {
			if !checked {
				return errBound
			}
			allow, err := r.allowed(node)
			if err != nil || peer == nil || peer.Node != node || peer.User != allow.User {
				clearCode(d)
				leaked = true
				return nil
			}
		}
		clearCode(d)
		d.Redeemed = time.Now()
		d.Used, d.UsedFor = true, node
		name = strings.Join(strings.Fields(name), " ")
		if name == "" || len(name) > 96 {
			name = "Device"
		}
		dev = Device{ID: strings.ToLower(rand.Text()[:12]), Name: name}
		if node != "" {
			// The node's one session, with chat; the session it replaces
			// and any earlier one from the node give way, as do its windows.
			for hash, old := range d.Paired {
				if old.Node == node || (replaces != "" && old.ID == replaces) {
					delete(d.Paired, hash)
				}
			}
			delete(d.Expect, node)
			dev.Chat, dev.Node = true, node
		}
		token = rand.Text()
		d.Paired[digest(token)] = dev
		return nil
	})
	if err != nil {
		return Device{}, "", err
	}
	if leaked {
		return Device{}, "", errLeaked
	}
	if token == "" {
		return Device{}, "", errCode
	}
	return dev, token, nil
}

// pairNode pairs the device on an allowed tailnet node, with chat, and
// revokes every earlier pairing of that node: one session per device. check
// runs first under the same lock and can refuse.
func (r Registry) pairNode(node, name string, check func(*devices) error) (Device, string, error) {
	var dev Device
	token := rand.Text()
	err := r.access(true, func(d *devices) error {
		if err := check(d); err != nil {
			return err
		}
		for hash, old := range d.Paired {
			if old.Node == node {
				delete(d.Paired, hash)
			}
		}
		name = strings.Join(strings.Fields(name), " ")
		if name == "" || len(name) > 96 {
			name = "Device"
		}
		dev = Device{ID: strings.ToLower(rand.Text()[:12]), Name: name, Chat: true, Node: node}
		d.Paired[digest(token)] = dev
		return nil
	})
	if err != nil {
		return Device{}, "", err
	}
	return dev, token, nil
}

func (r Registry) Devices() ([]Device, error) {
	list := []Device{}
	err := r.access(false, func(d *devices) error {
		for _, dev := range d.Paired {
			list = append(list, dev)
		}
		return nil
	})
	return list, err
}
func (r Registry) Set(id, mode string) error {
	revoked := ""
	err := r.access(true, func(d *devices) error {
		for hash, dev := range d.Paired {
			if dev.ID != id {
				continue
			}
			switch mode {
			case "on", "off":
				dev.Chat = mode == "on"
				d.Paired[hash] = dev
			case "revoke":
				delete(d.Paired, hash)
				revoked = dev.ID
			default:
				return errors.New("expected on, off or revoke")
			}
			return nil
		}
		return errors.New("unknown device")
	})
	if err == nil && revoked != "" {
		removeDeviceFiles(r.Root, revoked)
	}
	return err
}

// chatDatabasePath is the file a device's conversation is kept in.
func chatDatabasePath(root, id string) string {
	return filepath.Join(root, "chat-"+digest(id)+".db")
}

// deviceSettingsPath is the file a device's settings are kept in. It holds
// the device's push address, so a revoked device does not keep it.
func deviceSettingsPath(root, id string) string {
	return filepath.Join(root, "device-"+digest(id)+".json")
}

// deviceFilesIn names a file in root that is a device's (a conversation or
// settings file, as chatDatabasePath and deviceSettingsPath make them), or ""
// when there is none.
func deviceFilesIn(root string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "chat-") && strings.HasSuffix(name, ".db") ||
			strings.HasPrefix(name, "device-") && strings.HasSuffix(name, ".json") {
			return name, nil
		}
	}
	return "", nil
}

// removeDeviceFiles deletes what is kept for a device when the owner revokes
// it: its conversation, with the files sqlite keeps beside it (what it was
// shown, the chat and its pictures, is not kept for a device that is gone),
// and its settings file (device-<digest>.json: its push address, so the Mac
// cannot wake a device that is gone). A revoke is the only thing that does
// it; a device that merely pairs again (a new session from the same node)
// leaves the old one's files where they are. A service still holding the
// files open closes its session and deletes again (dropRevoked). A file that
// is not there is not a failure; any other is logged, and the revoke stands
// whatever happens here.
func removeDeviceFiles(root string, ids ...string) {
	for _, id := range ids {
		path := chatDatabasePath(root, id)
		settings := deviceSettingsPath(root, id)
		for _, name := range []string{path, path + "-wal", path + "-shm", path + "-journal", settings, padSettingsPath(root, id)} {
			if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
				log.Printf("revoke: could not delete %s: %v", filepath.Base(name), err)
			}
		}
	}
}

// pairedIDs is the IDs of the devices paired now.
func pairedIDs(d *devices) map[string]bool {
	ids := make(map[string]bool, len(d.Paired))
	for _, dev := range d.Paired {
		ids[dev.ID] = true
	}
	return ids
}

// RegistryStatus reads the device registry as the service does and says what
// it found, for `jevons status`: how many devices are paired, or why the
// registry cannot be read (the reason every pad's request is then refused with
// 503 and no device is judged revoked). It changes nothing.
func RegistryStatus(root string) (paired int, err error) {
	list, err := Registry{Root: root}.Devices()
	return len(list), err
}
