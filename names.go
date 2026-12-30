package main

import (
	"fmt"
	"slices"
	"strings"
)

// Readable names, in the manner of Task Manager: the file description of a
// program, the services inside a shared host process, and the application that
// opened a WebView2 process.

const (
	serviceHost = "svchost.exe"
	webView     = "msedgewebview2.exe"
)

// label is how a process is shown. group separates processes of one executable
// into their own rows, such as services, or WebView2 processes of different
// applications.
type label struct{ title, group string }

type service struct{ name, display string }

type instance struct {
	pid     uint32
	created uint64
}

// namer remembers what it has looked up for each running process.
type namer struct {
	// describe returns the file description of a running process; done is false
	// when it should be asked again later.
	describe func(pid uint32) (description string, done bool)
	services func() map[uint32][]service
	titles   map[instance]string
	hosts    map[instance][]service
	age      int // samples since the services were listed
}

// Services can start inside a running host, so list them again now and then.
const serviceRefresh = 30

func (n *namer) labels(proc map[uint32]process, parents map[uint32]uint32) map[uint32]label {
	titles := make(map[instance]string, len(proc))
	var hosts []instance
	stale := false
	for id, p := range proc {
		at := instance{id, p.created}
		title, known := n.titles[at]
		if !known && n.describe != nil && id != 0 {
			if d, done := n.describe(id); done {
				title, known = readable(d, p.name), true
			}
		}
		if known {
			titles[at] = title
		}
		if strings.EqualFold(p.name, serviceHost) {
			hosts = append(hosts, at)
			_, listed := n.hosts[at]
			stale = stale || !listed
		}
	}
	n.titles = titles // forgets processes that have exited
	n.age++
	if n.services != nil && len(hosts) > 0 && (stale || n.age >= serviceRefresh) {
		all := n.services()
		n.hosts = make(map[instance][]service, len(hosts))
		for _, at := range hosts {
			n.hosts[at] = all[at.pid]
		}
		n.age = 0
	}
	out := map[uint32]label{}
	for id, p := range proc {
		at := instance{id, p.created}
		l := label{title: titles[at]}
		switch {
		case strings.EqualFold(p.name, serviceHost):
			if named := hostLabel(n.hosts[at]); named != (label{}) {
				l = named
			}
		case strings.EqualFold(p.name, webView):
			if owner, ok := webViewOwner(id, proc, parents); ok {
				app := proc[owner]
				name := titles[instance{owner, app.created}]
				if name == "" {
					name = trimExe(app.name)
				}
				l = label{"WebView2 · " + name, strings.ToLower(app.name)}
			}
		}
		if l != (label{}) {
			out[id] = l
		}
	}
	return out
}

func trimExe(name string) string {
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		return name[:len(name)-4]
	}
	return name
}

// readable drops descriptions that add nothing to the file name.
func readable(description, name string) string {
	d := strings.TrimSpace(description)
	if strings.EqualFold(d, name) || strings.EqualFold(d, trimExe(name)) {
		return ""
	}
	return d
}

// hostLabel names a shared service host by the services it runs.
func hostLabel(list []service) label {
	if len(list) == 0 {
		return label{}
	}
	keys, names := make([]string, len(list)), make([]string, len(list))
	for i, s := range list {
		keys[i], names[i] = strings.ToLower(s.name), s.display
		if names[i] == "" {
			names[i] = s.name
		}
	}
	slices.Sort(keys)
	slices.Sort(names)
	title := "서비스 호스트: " + strings.Join(names[:min(2, len(names))], ", ")
	if len(names) > 2 {
		title += fmt.Sprintf(" 외 %d개", len(names)-2)
	}
	return label{title, strings.Join(keys, "+")}
}

// webViewOwner walks up from a WebView2 process to the application that opened
// it. A parent created after its child is a reused process ID.
func webViewOwner(id uint32, proc map[uint32]process, parents map[uint32]uint32) (uint32, bool) {
	for range 16 {
		up := parents[id]
		p, ok := proc[up]
		if up == 0 || !ok || p.created > proc[id].created {
			break
		}
		id = up
		if !strings.EqualFold(p.name, webView) {
			return id, true
		}
	}
	return 0, false
}

// dosPath turns a native path (\Device\HarddiskVolume3\...) into one with a
// drive letter. It returns "" when no local drive matches, so that nothing is
// read from a network share.
func dosPath(native string, drives map[string]string) string {
	for device, drive := range drives {
		if len(native) > len(device) && native[len(device)] == '\\' && strings.EqualFold(native[:len(device)], device) {
			return drive + native[len(device):]
		}
	}
	return ""
}
