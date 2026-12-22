// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/marcelocantos/jevons/internal/service"
)

const appletUsage = `usage: jevons applet put NAME --title TITLE [--about TEXT] --file PATH|-
       jevons applet start NAME [--show] [--device NAME] [KEY=VALUE ...]
       jevons applet set NAME KEY=VALUE ...      (VALUE is JSON, else a string; KEY=null removes it)
       jevons applet poke NAME KEY ...           (sets each KEY to the service's time, in ms)
       jevons applet show NAME [--device NAME] [KEY=VALUE ...]
       jevons applet stop|hide|remove|get NAME
       jevons applet list
NAME/RUN is one of several runs of NAME at once: jevons applet start beeper/eggs --device fold label=Eggs interval=60`

// applet sends one command to the running service (docs/design/applets.md)
// and prints what it answers: nothing for a change, JSON for list and get.
func applet(root string, args []string, out io.Writer) error {
	c, err := parseApplet(args, os.Stdin)
	if err != nil {
		return err
	}
	reply, err := service.Applet(root, c)
	if err != nil {
		return err
	}
	if c.Op != "list" && c.Op != "get" {
		return nil
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, reply, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(reply)
	}
	pretty.WriteByte('\n')
	_, err = out.Write(pretty.Bytes())
	return err
}

func parseApplet(args []string, stdin io.Reader) (service.AppletCommand, error) {
	var c service.AppletCommand
	if len(args) == 0 {
		return c, errors.New(appletUsage)
	}
	c.Op = args[0]
	if c.Op == "list" {
		if len(args) != 1 {
			return c, errors.New(appletUsage)
		}
		return c, nil
	}
	if len(args) < 2 || strings.HasPrefix(args[1], "-") {
		return c, errors.New(appletUsage)
	}
	c.Name = args[1]
	fs := flag.NewFlagSet("applet "+c.Op, flag.ContinueOnError)
	var file, device string
	var aimed bool
	switch c.Op {
	case "put":
		fs.StringVar(&c.Title, "title", "", "a short title, shown on the applet's sheet")
		fs.StringVar(&c.About, "about", "", "what it does and the state keys it reads, for agents")
		fs.StringVar(&file, "file", "", "the Luau source, or - for standard input")
	case "start", "show":
		if c.Op == "start" {
			fs.BoolVar(&c.Show, "show", false, "also pop up its sheet")
		}
		fs.Func("device", "aim it at one pad, by its name or a part of it (empty: every pad)", func(v string) error {
			device, aimed = v, true
			return nil
		})
	case "set", "poke", "stop", "hide", "remove", "get":
	default:
		return c, errors.New(appletUsage)
	}
	if err := fs.Parse(args[2:]); err != nil {
		return c, err
	}
	if aimed {
		c.Device = &device
	}
	rest := fs.Args()
	switch c.Op {
	case "put":
		if file == "" || len(rest) != 0 {
			return c, errors.New(appletUsage)
		}
		var src []byte
		var err error
		if file == "-" {
			src, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
		} else {
			src, err = os.ReadFile(file)
		}
		if err != nil {
			return c, err
		}
		c.Source = string(src)
	case "poke":
		if len(rest) == 0 {
			return c, errors.New(appletUsage)
		}
		c.Keys = rest
	case "start", "show", "set":
		if c.Op == "set" && len(rest) == 0 {
			return c, errors.New(appletUsage)
		}
		for _, kv := range rest {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				return c, fmt.Errorf("expected KEY=VALUE, got %q", kv)
			}
			if c.State == nil {
				c.State = map[string]json.RawMessage{}
			}
			if json.Valid([]byte(v)) && v != "" {
				c.State[k] = json.RawMessage(v)
			} else {
				quoted, _ := json.Marshal(v)
				c.State[k] = quoted
			}
		}
	default:
		if len(rest) != 0 {
			return c, errors.New(appletUsage)
		}
	}
	return c, nil
}
