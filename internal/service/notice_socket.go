// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// A single bounded JSON assertion per local connection. No TCP route,
// token or config credential. Both parties check the kernel's peer uid.
const noticeSocket = "notices.sock"

// noticeTimeout bounds one local exchange, from the dial to the reply. It is
// a variable only so that a test on a busy machine can lengthen it
// (SetNoticeTimeout): the gate at load 100 or more stalled a process for more
// than five seconds, and the read timed out (TestLocationCommand, cv 7778).
var noticeTimeout = 5 * time.Second

// SetNoticeTimeout changes noticeTimeout and returns what puts it back. Call
// it before the service starts, or after it has stopped: it is not guarded.
// For tests, which are the only callers.
func SetNoticeTimeout(d time.Duration) (restore func()) {
	was := noticeTimeout
	noticeTimeout = d
	return func() { noticeTimeout = was }
}

const maxNoticeBytes = 48 << 10 // includes JSON escaping of all fields
// A reply comes from this user's own service and may be larger than any
// request: `jevons applet list` and `get` carry sources and every pad's report.
const maxReplyBytes = 8 << 20

func noticePath(root string) (string, error) {
	if err := privateRoot(root); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("Jevons home belongs to another user")
	}
	return filepath.Join(root, noticeSocket), nil
}

// noticeAtTerminal says whether the peer has a controlling terminal
// (noticePeerTTY), and false when that cannot be read. A variable only so a
// test, which runs with none, can stand in for the owner at one.
var noticeAtTerminal = func(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var tty bool
	var lookup error
	if err = raw.Control(func(fd uintptr) { tty, lookup = noticePeerTTY(int(fd)) }); err != nil || lookup != nil {
		return false
	}
	return tty
}

// stepUpNeedsTerminal is why a local step-up request is refused for where it
// came from, or "". The Mac's word for a pairing's chat when no device can
// approve (trust with Confirm) is what `jevons pad trust` sends after the
// owner typed the device's id at a terminal. The service cannot see the
// typing, but it can see whether the request came from a process with a
// terminal: an agent's tool, an MCP server or a script run in the background
// has none as it is started. That is a speed bump and not prevention: any of
// them can make itself a pseudo-terminal and ask again from it. It stops a
// request sent by mistake or by habit. What stands against one sent on
// purpose is in trust: an approver, or the hour after the last one went,
// refuses it, and every pad is warned.
func stepUpNeedsTerminal(c StepUpCommand, atTerminal func() bool) string {
	if c.Op == "trust" && c.Confirm && !atTerminal() {
		return "giving a device chat on the Mac's word takes the owner at a terminal: run jevons pad trust ID there"
	}
	return ""
}

func checkNoticePeer(c *net.UnixConn) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var uid uint32
	var lookup error
	if err = raw.Control(func(fd uintptr) { uid, lookup = noticePeerUID(int(fd)) }); err != nil {
		return err
	}
	if lookup != nil {
		return lookup
	}
	if uid != uint32(os.Geteuid()) {
		return errors.New("notice peer belongs to another user")
	}
	return nil
}

// StartNotices runs before accepting pads. Stop it before closing the server.
func (s *Server) StartNotices() (func(), error) {
	root := s.registry.Root
	path, err := noticePath(root)
	if err != nil {
		return nil, err
	}
	// Hold the lock through unlink on shutdown. A second process must
	// never unlink a live socket when recovering a stale one.
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			lock.Close()
		}
	}()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("notice socket lock: %w", err)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("refusing to replace a non-socket notice path")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !started {
			ln.Close()
		}
	}()
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	if err = s.importTopics(root); err != nil {
		return nil, err
	}
	if s.applets, err = openAppletBook(root); err != nil {
		return nil, err
	}
	if err = s.publishAppletTopics(); err != nil {
		s.applets.close()
		s.applets = nil
		return nil, err
	}
	started = true
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					log.Printf("notice listener stopped: %v", err)
				}
				return
			}
			s.serveNotice(conn)
		}
	}()
	return func() {
		ln.Close()
		<-done
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.applets.close(); err != nil {
			log.Printf("close applets: %v", err)
		}
		s.applets = nil
		// Unlock, not only close: a child being started at this moment shares
		// the lock until it execs, and the next start would find it held.
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
			log.Printf("notice socket unlock: %v", err)
		}
		lock.Close()
	}, nil
}

func (s *Server) serveNotice(c *net.UnixConn) {
	defer c.Close()
	if c.SetDeadline(time.Now().Add(noticeTimeout)) != nil || checkNoticePeer(c) != nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(c, maxNoticeBytes+1))
	if err != nil {
		return
	}
	var n LocalRequest
	reply := "ok"
	if len(data) > maxNoticeBytes || !utf8.Valid(data) || json.Unmarshal(data, &n) != nil {
		reply = "invalid notice request"
	} else if n.OwnerCall != nil {
		if n.Heard != nil || n.Why != nil || n.Presence != nil || n.State != nil || n.PadView != nil ||
			n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil ||
			n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlOwnerCall(*n.OwnerCall, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("owner call response: %v", err)
			}
			return
		}
	} else if n.Heard != nil {
		if n.Why != nil || n.Presence != nil || n.State != nil || n.PadView != nil || n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else {
			answer := heardAnswer{}
			if drives, err := s.heard(*n.Heard, time.Now()); err != nil {
				answer.Error = err.Error()
			} else {
				answer.Drives = drives
			}
			if err := json.NewEncoder(c).Encode(answer); err != nil {
				log.Printf("heard response: %v", err)
			}
			return
		}
	} else if n.Why != nil {
		if n.Presence != nil || n.State != nil || n.PadView != nil || n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else {
			answer := map[string]any{}
			if r, err := s.why(*n.Why); err != nil {
				answer["error"] = err.Error()
			} else {
				answer["why"] = r
			}
			if err := json.NewEncoder(c).Encode(answer); err != nil {
				log.Printf("why response: %v", err)
			}
			return
		}
	} else if n.Presence != nil {
		if n.State != nil || n.PadView != nil || n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else {
			answer := map[string]any{}
			if r, err := s.presenceReading(*n.Presence); err != nil {
				answer["error"] = err.Error()
			} else {
				answer["presence"] = r
			}
			if err := json.NewEncoder(c).Encode(answer); err != nil {
				log.Printf("presence response: %v", err)
			}
			return
		}
	} else if n.State != nil {
		if n.PadView != nil || n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlState(*n.State, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("state response: %v", err)
			}
			return
		}
	} else if n.CameraLook != nil {
		if n.PadView != nil || n.Outbound != nil || n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlCameraLook(*n.CameraLook, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("camera look response: %v", err)
			}
			return
		}
	} else if n.PadView != nil {
		if n.Open != nil || n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlPadView(*n.PadView, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("pad view response: %v", err)
			}
			return
		}
	} else if n.Open != nil {
		if n.Memory != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlOpen(*n.Open, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("open response: %v", err)
			}
			return
		}
	} else if n.Memory != nil {
		if n.Outbound != nil || n.StepUp != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else {
			answer := map[string]any{}
			if r, err := s.memoryNow(*n.Memory); err != nil {
				answer["error"] = err.Error()
			} else {
				answer["memory"] = r
			}
			if err := json.NewEncoder(c).Encode(answer); err != nil {
				log.Printf("memory response: %v", err)
			}
			return
		}
	} else if n.Outbound != nil {
		if n.StepUp != nil || n.Memory != nil || n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if s.outbound == nil {
			reply = "outbound messages are off"
		} else {
			if err := json.NewEncoder(c).Encode(s.outbound.command(*n.Outbound)); err != nil {
				log.Printf("outbound response: %v", err)
			}
			return
		}
	} else if n.StepUp != nil {
		if n.Practice != nil || n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if s.stepup == nil {
			reply = "step-up is off"
		} else {
			if n.StepUp.Op == "trust" || n.StepUp.Op == "pairings" || n.StepUp.Op == "keys" {
				// Answered from the registry as it is now, not as of the last
				// look: a pairing made a moment ago is known.
				s.reviewPairings()
			}
			// The Mac's word from no terminal is no word: the request is
			// answered as the same one without it, which asks a fingerprint
			// where one can be given and gives nothing where none can.
			cmd := *n.StepUp
			why := stepUpNeedsTerminal(cmd, func() bool { return noticeAtTerminal(c) })
			if why != "" {
				cmd.Confirm = false
			}
			reply := s.stepup.command(cmd)
			if why != "" && reply.Status == "bootstrap" {
				log.Printf("step-up: refused a chat grant on the Mac's word for device %s: the request came from no terminal", cmd.Device)
				reply = StepUpReply{StepUp: true, Problem: why}
			}
			if err := json.NewEncoder(c).Encode(reply); err != nil {
				log.Printf("step-up response: %v", err)
			}
			return
		}
	} else if n.Practice != nil {
		if n.Applet != nil || n.Location != nil || n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.changePractice(n.Practice); err != nil {
			reply = err.Error()
		} else {
			_ = json.NewEncoder(c).Encode(map[string]string{"practice": result})
			return
		}
	} else if n.Applet != nil {
		if n.NoticeChange.given() || n.Location != nil {
			reply = "ambiguous local request"
		} else if result, err := s.changeApplet(*n.Applet); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("applet response: %v", err)
			}
			return
		}
	} else if n.Location != nil {
		if n.NoticeChange.given() {
			reply = "ambiguous local request"
		} else if result, err := s.controlLocation(*n.Location, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("location response: %v", err)
			}
			return
		}
	} else if err := n.NoticeChange.fromProducer(); err != nil {
		reply = err.Error()
	} else if err := s.changeNotice(n.NoticeChange); err != nil {
		reply = err.Error()
	} else if _, warnings := screenNotice(n.NoticeChange); len(warnings) > 0 {
		reply = noticeWarned + strings.Join(warnings, "; ")
	}
	if err := json.NewEncoder(c).Encode(reply); err != nil {
		log.Printf("notice response: %v", err)
	}
}

// noticeWarned starts a reply that raised the notice and left part of it out.
const noticeWarned = "ok, but: "

// Notify sends one assertion. A nil error means the card is up.
func Notify(root string, n NoticeChange) error {
	_, err := NotifyWarned(root, n)
	return err
}

// NotifyWarned is Notify for a producer that is told what of its notice was
// left out or held back: warning is "" for nothing.
func NotifyWarned(root string, n NoticeChange) (warning string, err error) {
	if err := n.fromProducer(); err != nil {
		return "", err
	}
	n, warnings := screenNotice(n)
	// Commands too large to send with the rest are left out too, rather
	// than have the service refuse the request and lose the card.
	for len(n.Run) > 0 {
		raw, err := json.Marshal(n)
		if err != nil {
			return "", err
		}
		if len(raw) < maxNoticeBytes {
			break
		}
		const line = "A command has no button. The notice is too large with it."
		n.Run, n.Withheld, warnings = n.Run[:len(n.Run)-1], append(n.Withheld, line), append(warnings, line)
	}
	var reply string
	if err := localRequest(root, n, &reply); err != nil {
		return "", err
	}
	said, partly := strings.CutPrefix(reply, noticeWarned)
	if reply != "ok" && !partly {
		return "", errors.New(reply)
	}
	if len(warnings) > 0 {
		return strings.Join(warnings, "; "), nil
	}
	if partly {
		return said, nil
	}
	return "", nil
}

func localRequest(root string, request, reply any) error {
	path, err := noticePath(root)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("unix", path, noticeTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	c := conn.(*net.UnixConn)
	if err = c.SetDeadline(time.Now().Add(noticeTimeout)); err != nil {
		return err
	}
	if err = checkNoticePeer(c); err != nil {
		return err
	}
	if err = json.NewEncoder(c).Encode(request); err != nil {
		return err
	}
	if err = c.CloseWrite(); err != nil {
		return err
	}
	return json.NewDecoder(io.LimitReader(c, maxReplyBytes)).Decode(reply)
}
