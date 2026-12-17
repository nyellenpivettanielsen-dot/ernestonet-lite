package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Binding struct {
	ID      string
	MAC     string
	Comment string
}

type ActiveDevice struct {
	Username string
	MAC      string
	IP       string
	HostName string
	Uptime   string
	Connected bool
	Authenticated bool
}

// Router é a única parte que conversa com o RouterOS.
type Router interface {
	MACFor(ip string) (string, error)
	ListBindings() ([]Binding, error)
	ListActiveDevices() ([]ActiveDevice, error)
	AddBinding(mac, comment string) error
	RemoveBinding(id string) error
	Kick(mac string)
}

var reMAC = regexp.MustCompile(`^([0-9A-F]{2}:){5}[0-9A-F]{2}$`)

func normMAC(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if reMAC.MatchString(s) {
		return s
	}
	return ""
}

// ---------- RouterOS REST (HTTP na rede privada do container) ----------

type RosREST struct {
	base, user, pass string
	c                *http.Client
}

func NewRosREST(base, user, pass string) *RosREST {
	return &RosREST{
		base: strings.TrimRight(base, "/"),
		user: user,
		pass: pass,
		c:    &http.Client{Timeout: 8 * time.Second},
	}
}

func (r *RosREST) do(method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, r.base+"/rest"+path, rd)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(r.user, r.pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("routeros %s %s: HTTP %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func (r *RosREST) list(path string) ([]map[string]any, error) {
	data, err := r.do("GET", path, nil)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func str(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

// MACFor descobre o MAC pelo IP de origem. O cliente não informa o MAC: quem diz é o roteador.
func (r *RosREST) MACFor(ip string) (string, error) {
	q := url.QueryEscape(ip)
	for _, p := range []string{
		"/ip/hotspot/host?address=",
		"/ip/arp?address=",
		"/ip/dhcp-server/lease?address=",
	} {
		rows, err := r.list(p + q)
		if err != nil {
			continue
		}
		for _, row := range rows {
			if m := normMAC(str(row, "mac-address")); m != "" {
				return m, nil
			}
		}
	}
	return "", fmt.Errorf("MAC não encontrado para o IP %s", ip)
}

// ListActiveDevices lê os hosts atualmente presentes no Hotspot. Isso inclui
// aparelhos liberados por ip-binding bypassed, que podem não aparecer em
// /ip/hotspot/active. O nome vem da concessão DHCP, quando anunciado.
func (r *RosREST) ListActiveDevices() ([]ActiveDevice, error) {
	hosts, err := r.list("/ip/hotspot/host")
	if err != nil {
		return nil, err
	}
	activeRows, _ := r.list("/ip/hotspot/active")
	activeByMAC := make(map[string]map[string]any, len(activeRows))
	for _, row := range activeRows {
		if mac := normMAC(str(row, "mac-address")); mac != "" {
			activeByMAC[mac] = row
		}
	}
	leases, _ := r.list("/ip/dhcp-server/lease")
	names := make(map[string]string, len(leases))
	for _, lease := range leases {
		mac := normMAC(str(lease, "mac-address"))
		if mac != "" {
			names[mac] = str(lease, "host-name")
		}
	}
	out := make([]ActiveDevice, 0, len(hosts))
	for _, host := range hosts {
		mac := normMAC(str(host, "mac-address"))
		if mac == "" {
			continue
		}
		authorized := strings.EqualFold(str(host, "authorized"), "true")
		bypassed := strings.EqualFold(str(host, "bypassed"), "true")
		if !authorized && !bypassed {
			continue
		}
		active := activeByMAC[mac]
		username, uptime := "", str(host, "uptime")
		if active != nil {
			username, uptime = str(active, "user"), str(active, "uptime")
			if uptime == "" { uptime = str(host, "uptime") }
		}
		out = append(out, ActiveDevice{
			Username: username, MAC: mac, IP: str(host, "address"),
			HostName: names[mac], Uptime: uptime, Connected: true, Authenticated: active != nil,
		})
	}
	return out, nil
}

func (r *RosREST) ListBindings() ([]Binding, error) {
	rows, err := r.list("/ip/hotspot/ip-binding")
	if err != nil {
		return nil, err
	}
	out := make([]Binding, 0, len(rows))
	for _, row := range rows {
		out = append(out, Binding{ID: str(row, ".id"), MAC: normMAC(str(row, "mac-address")), Comment: str(row, "comment")})
	}
	return out, nil
}

func (r *RosREST) AddBinding(mac, comment string) error {
	_, err := r.do("PUT", "/ip/hotspot/ip-binding", map[string]string{
		"mac-address": mac,
		"type":        "bypassed",
		"comment":     comment,
	})
	return err
}

func (r *RosREST) RemoveBinding(id string) error {
	_, err := r.do("DELETE", "/ip/hotspot/ip-binding/"+id, nil)
	return err
}

// Kick derruba sessões/hosts do MAC para que a mudança valha na hora.
func (r *RosREST) Kick(mac string) {
	q := url.QueryEscape(mac)
	for _, base := range []string{"/ip/hotspot/active", "/ip/hotspot/host"} {
		rows, err := r.list(base + "?mac-address=" + q)
		if err != nil {
			continue
		}
		for _, row := range rows {
			if id := str(row, ".id"); id != "" {
				if _, err := r.do("DELETE", base+"/"+id, nil); err != nil {
					log.Printf("kick %s: %v", mac, err)
				}
			}
		}
	}
}

// ---------- Roteador falso, só para testar no computador ----------

type MockRouter struct {
	mu sync.Mutex
	n  int
	b  map[string]Binding
}

func NewMockRouter() *MockRouter { return &MockRouter{b: map[string]Binding{}} }

func (m *MockRouter) MACFor(ip string) (string, error) { return "AA:BB:CC:00:00:01", nil }

func (m *MockRouter) ListBindings() ([]Binding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Binding{}
	for _, b := range m.b {
		out = append(out, b)
	}
	return out, nil
}

func (m *MockRouter) ListActiveDevices() ([]ActiveDevice, error) {
	return []ActiveDevice{}, nil
}

func (m *MockRouter) AddBinding(mac, comment string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n++
	id := fmt.Sprintf("*%d", m.n)
	m.b[id] = Binding{ID: id, MAC: mac, Comment: comment}
	log.Printf("[mock] LIBERA %s (%s)", mac, comment)
	return nil
}

func (m *MockRouter) RemoveBinding(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.b[id]; ok {
		log.Printf("[mock] BLOQUEIA %s (%s)", b.MAC, b.Comment)
		delete(m.b, id)
	}
	return nil
}

func (m *MockRouter) Kick(mac string) {}
