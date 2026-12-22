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
	"syscall"
	"time"
	"unicode/utf8"
)

// A single bounded JSON assertion per local connection. No TCP route,
// token or config credential. Both parties check the kernel's peer uid.
const noticeSocket = "notices.sock"
const noticeTimeout = 5 * time.Second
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
	var n struct {
		NoticeChange
		Location *LocationCommand
		Applet   *AppletCommand
		Practice json.RawMessage
	}
	reply := "ok"
	if len(data) > maxNoticeBytes || !utf8.Valid(data) || json.Unmarshal(data, &n) != nil {
		reply = "invalid notice request"
	} else if n.Practice != nil {
		if n.Applet != nil || n.Location != nil || n.NoticeChange != (NoticeChange{}) {
			reply = "ambiguous local request"
		} else if result, err := s.changePractice(n.Practice); err != nil {
			reply = err.Error()
		} else {
			_ = json.NewEncoder(c).Encode(map[string]string{"practice": result})
			return
		}
	} else if n.Applet != nil {
		if n.NoticeChange != (NoticeChange{}) || n.Location != nil {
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
		if n.NoticeChange != (NoticeChange{}) {
			reply = "ambiguous local request"
		} else if result, err := s.controlLocation(*n.Location, time.Now()); err != nil {
			reply = err.Error()
		} else {
			if err := json.NewEncoder(c).Encode(result); err != nil {
				log.Printf("location response: %v", err)
			}
			return
		}
	} else if err := s.changeNotice(n.NoticeChange); err != nil {
		reply = err.Error()
	}
	if err := json.NewEncoder(c).Encode(reply); err != nil {
		log.Printf("notice response: %v", err)
	}
}

func Notify(root string, n NoticeChange) error {
	if err := n.validate(); err != nil {
		return err
	}
	var reply string
	if err := localRequest(root, n, &reply); err != nil {
		return err
	}
	if reply != "ok" {
		return errors.New(reply)
	}
	return nil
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
