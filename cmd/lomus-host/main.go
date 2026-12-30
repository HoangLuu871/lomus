//go:build unix

// Command lomus-host is the helper Lomus puts on a host as ~/.lomus/bin/lomus.
// It keeps terminal sessions running after you disconnect.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"lomus/internal/agents"
	"lomus/internal/hostlink"
	"lomus/internal/session"
)

const usage = `lomus keeps terminal sessions running on this host.

  lomus list                     show the running sessions
  lomus attach NAME              open one here; press ctrl+] to leave it running
  lomus new NAME [FOLDER [CMD]]  start one, typing CMD into its shell
  lomus rename NAME NEW-NAME
  lomus kill NAME                end one and everything running in it
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
}

func run(args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	byKey := func(f func(id string) error) error {
		i, err := session.Find(arg(1))
		if err != nil {
			return err
		}
		return f(i.ID)
	}
	switch arg(0) {
	case "version":
		self, err := os.Executable()
		if err != nil {
			return err
		}
		f, err := os.Open(self)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)
		fmt.Printf("%x\n", h.Sum(nil))
		return err
	case "list":
		return list(arg(1) == "--json")
	case "link":
		return hostlink.Serve(os.Stdin, os.Stdout)
	case "watch":
		return watch()
	case "new":
		id, err := session.New(arg(1), arg(2), arg(3))
		if err == nil {
			fmt.Println(id)
		}
		return err
	case "serve":
		return session.Serve(args[1:])
	case "attach":
		if arg(1) == "--app" || arg(1) == "--packed" {
			return session.Attach(arg(2), false, arg(1) == "--packed")
		}
		return byKey(func(id string) error { return session.Attach(id, true, false) })
	case "rename":
		if arg(2) == "" {
			return fmt.Errorf("give the new name too")
		}
		return byKey(func(id string) error { return session.Rename(id, arg(2)) })
	case "kill":
		return byKey(session.Kill)
	}
	fmt.Print(usage)
	return nil
}

func list(asJSON bool) error {
	all, err := session.List()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	for _, i := range all {
		if asJSON {
			if err := enc.Encode(i); err != nil {
				return err
			}
			continue
		}
		note := ""
		if i.Attached > 0 {
			note = "  (open elsewhere)"
		}
		fmt.Printf("%-20s %s%s\n", i.Name, i.Path, note)
	}
	return nil
}

// watch prints a line whenever something Lomus shows has changed. It ends when
// stdin closes, which is how it learns that the connection has gone.
func watch() error {
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
	last := ""
	for {
		all, err := session.List()
		if err != nil {
			return err
		}
		now := ""
		for _, i := range all {
			now += fmt.Sprintln(i.ID, i.Name, i.Path, i.Attached, agents.Classify(i.Title, i.Screen))
		}
		if now != last {
			if _, err := fmt.Println("changed"); err != nil {
				return err
			}
			last = now
		}
		time.Sleep(400 * time.Millisecond)
	}
}
