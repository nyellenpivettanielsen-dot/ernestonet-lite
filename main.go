package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

// ---------- configuração (variáveis de ambiente) ----------

type Config struct {
	Listen, DataDir                   string
	TLSAddr, TLSCertFile, TLSKeyFile   string
	RouterURL, RouterUser, RouterPass string
	AdminUser, AdminPass, SecretKey   string
	AdminNets                         []*net.IPNet
	MaxDevices, WindowMin, CooldownMin int
	DefaultPrice, DefaultDays         int
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func loadConfig() (*Config, error) {
	c := &Config{
		Listen:       env("LISTEN", ":8080"),
		TLSAddr:      env("TLS_ADDR", ":8443"),
		TLSCertFile:  os.Getenv("TLS_CERT_FILE"),
		TLSKeyFile:   os.Getenv("TLS_KEY_FILE"),
		DataDir:      env("DATA_DIR", "/data"),
		RouterURL:    os.Getenv("ROUTER_URL"),
		RouterUser:   env("ROUTER_USER", "ernesto-api"),
		RouterPass:   os.Getenv("ROUTER_PASS"),
		AdminUser:    env("ADMIN_USER", "ernesto"),
		AdminPass:    os.Getenv("ADMIN_PASS"),
		SecretKey:    os.Getenv("SECRET_KEY"),
		MaxDevices:   envInt("MAX_DEVICES", 3),
		WindowMin:    envInt("PAY_WINDOW_MIN", 10),
		CooldownMin:  envInt("PAY_WINDOW_COOLDOWN_MIN", 360),
		DefaultPrice: envInt("PRICE_CENTS", 1500),
		DefaultDays:  envInt("PLAN_DAYS", 30),
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return nil, errors.New("TLS_CERT_FILE e TLS_KEY_FILE devem ser configurados juntos")
	}
	if c.TLSCertFile != "" {
		for _, path := range []string{c.TLSCertFile, c.TLSKeyFile} {
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("arquivo TLS ausente ou inválido: %s", path)
			}
		}
	}
	if len(c.AdminPass) < 10 {
		return nil, errors.New("ADMIN_PASS precisa ter ao menos 10 caracteres")
	}
	if len(c.SecretKey) < 16 {
		return nil, errors.New("SECRET_KEY precisa ter ao menos 16 caracteres")
	}
	if c.RouterURL != "" && c.RouterPass == "" {
		return nil, errors.New("ROUTER_PASS é obrigatório quando ROUTER_URL está definido")
	}
	for _, s := range strings.Split(env("ADMIN_CIDRS", "192.168.88.0/24"), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("ADMIN_CIDRS inválido: %q", s)
		}
		c.AdminNets = append(c.AdminNets, n)
	}
	if len(c.AdminNets) == 0 {
		return nil, errors.New("ADMIN_CIDRS não pode ficar vazio")
	}
	return c, nil
}

// ---------- app ----------

type session struct {
	user  string
	admin bool
	exp   time.Time
}

type limiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string][]time.Time{}} }

func (l *limiter) recent(key string, win time.Duration) []time.Time {
	cut := time.Now().Add(-win)
	var out []time.Time
	for _, t := range l.m[key] {
		if t.After(cut) {
			out = append(out, t)
		}
	}
	return out
}

func (l *limiter) blocked(key string, max int, win time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := l.recent(key, win)
	l.m[key] = v
	return len(v) >= max
}

func (l *limiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m[key] = append(l.m[key], time.Now())
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, key)
}

func (l *limiter) purge() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k := range l.m {
		v := l.recent(k, time.Hour)
		if len(v) == 0 {
			delete(l.m, k)
		} else {
			l.m[k] = v
		}
	}
}

type App struct {
	cfg       *Config
	st        *Store
	rt        Router
	dev       bool
	key       []byte
	providers map[string]Provider
	dummy     string

	smu      sync.Mutex
	sessions map[string]*session
	rl       *limiter

	recMu sync.Mutex

	qmu sync.Mutex
	qr  map[string]Charge

	lastCheck map[string]time.Time // usado só pelo laço de pagamentos

	deviceStatusMu sync.RWMutex
	deviceStatus []ActiveDevice
	deviceStatusErr string
	deviceStatusAt time.Time
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		log.Fatal(err)
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "state.json"), cfg.DefaultPrice, cfg.DefaultDays)
	if err != nil {
		log.Fatal(err)
	}
	sum := sha256.Sum256([]byte(cfg.SecretKey))
	a := &App{
		cfg:       cfg,
		st:        st,
		key:       sum[:],
		providers: map[string]Provider{},
		sessions:  map[string]*session{},
		rl:        newLimiter(),
		qr:        map[string]Charge{},
		lastCheck: map[string]time.Time{},
		dummy:     hashPass("senha-falsa-para-igualar-tempo"),
	}
	a.providers["mercadopago"] = &MercadoPago{c: &http.Client{Timeout: 20 * time.Second}}
	if cfg.RouterURL == "" {
		a.dev = true
		a.rt = NewMockRouter()
		a.providers["mock"] = NewMockProvider()
		log.Println("MODO DE TESTE: ROUTER_URL vazio, usando roteador e gateway falsos")
	} else {
		a.rt = NewRosREST(cfg.RouterURL, cfg.RouterUser, cfg.RouterPass)
	}
	go a.loop()
	handler := a.routes()
	if cfg.TLSCertFile != "" {
		tlsSrv := &http.Server{
			Addr:              cfg.TLSAddr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       60 * time.Second,
			TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		}
		go func() {
			log.Printf("ErnestoNet Lite HTTPS ouvindo em %s", cfg.TLSAddr)
			if err := tlsSrv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile); err != nil && err != http.ErrServerClosed {
				log.Fatalf("servidor HTTPS: %v", err)
			}
		}()
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("ErnestoNet Lite ouvindo em %s", cfg.Listen)
	log.Fatal(srv.ListenAndServe())
}

// ---------- laços de fundo ----------

func (a *App) loop() {
	a.reconcile()
	a.refreshDeviceStatus()
	t := time.NewTicker(5 * time.Second)
	n := 0
	for range t.C {
		n++
		a.pollPayments()
		if n%6 == 0 {
			a.reconcile()
			a.cleanup()
		}
		// Atualiza a presença dos aparelhos a cada 15 s. A reconciliação
		// de pagamentos e bindings continua no intervalo próprio de 30 s.
		if n%3 == 0 {
			a.refreshDeviceStatus()
		}
	}
}

func (a *App) refreshDeviceStatus() {
	devices, err := a.rt.ListActiveDevices()
	a.deviceStatusMu.Lock()
	defer a.deviceStatusMu.Unlock()
	a.deviceStatusAt = time.Now()
	if err != nil {
		a.deviceStatusErr = err.Error()
		log.Printf("verificação de dispositivos conectados: %v", err)
		return
	}
	a.deviceStatus = append([]ActiveDevice(nil), devices...)
	a.deviceStatusErr = ""
}

func (a *App) deviceStatusSnapshot() ([]ActiveDevice, string, time.Time) {
	a.deviceStatusMu.RLock()
	defer a.deviceStatusMu.RUnlock()
	return append([]ActiveDevice(nil), a.deviceStatus...), a.deviceStatusErr, a.deviceStatusAt
}

func (a *App) cleanup() {
	now := time.Now()
	a.smu.Lock()
	for k, s := range a.sessions {
		if now.After(s.exp) {
			delete(a.sessions, k)
		}
	}
	a.smu.Unlock()
	a.rl.purge()
}

// reconcile compara quem DEVE ter internet com o que o roteador tem e corrige.
// É idempotente: se o roteador reiniciar ou perder regras, na próxima rodada tudo volta.
func (a *App) reconcile() {
	a.recMu.Lock()
	defer a.recMu.Unlock()
	now := time.Now()
	want := map[string]string{}
	a.st.mu.Lock()
	for _, ac := range a.st.S.Accounts {
		if !ac.Blocked && ac.Expiry.After(now) {
			for _, d := range ac.Devices {
				if d.Status=="" || d.Status=="approved" { want[d.MAC] = "ernestonet:" + ac.Username }
			}
		}
	}
	for mac, until := range a.st.S.Windows {
		if until.After(now) {
			if _, ok := want[mac]; !ok {
				want[mac] = "ernestonet:janela-pix"
			}
		} else {
			delete(a.st.S.Windows, mac)
		}
	}
	a.st.mu.Unlock()

	cur, err := a.rt.ListBindings()
	if err != nil {
		log.Printf("reconcile: %v", err)
		return
	}
	have := map[string][]Binding{}
	for _, b := range cur {
		if strings.HasPrefix(b.Comment, "ernestonet:") && b.MAC != "" {
			have[b.MAC] = append(have[b.MAC], b)
		}
	}
	for mac, comment := range want {
		bs := have[mac]
		if len(bs) == 0 {
			if err := a.rt.AddBinding(mac, comment); err != nil {
				log.Printf("libera %s: %v", mac, err)
				continue
			}
			a.rt.Kick(mac)
			continue
		}
		for _, extra := range bs[1:] {
			_ = a.rt.RemoveBinding(extra.ID)
		}
	}
	for mac, bs := range have {
		if _, ok := want[mac]; ok {
			continue
		}
		for _, b := range bs {
			if err := a.rt.RemoveBinding(b.ID); err != nil {
				log.Printf("bloqueia %s: %v", mac, err)
			}
		}
		a.rt.Kick(mac)
	}
}

// pollPayments consulta o gateway (o roteador sempre inicia a conexão: não precisa de webhook).
func (a *App) pollPayments() {
	type job struct {
		ref, provider, pid string
		cents              int
	}
	var jobs []job
	now := time.Now()
	a.st.mu.Lock()
	changed := false
	for ref, p := range a.st.S.Payments {
		if p.Status != "pending" {
			continue
		}
		age := now.Sub(p.Created)
		if age > 26*time.Hour {
			p.Status = "failed"
			changed = true
			continue
		}
		if age > 30*time.Minute && now.Sub(a.lastCheck[ref]) < time.Minute {
			continue
		}
		a.lastCheck[ref] = now
		jobs = append(jobs, job{ref, p.Provider, p.ProviderID, p.Cents})
	}
	if changed {
		_ = a.st.save()
	}
	tokens := map[string]string{}
	for k, v := range a.st.S.Settings.Tokens {
		tokens[k] = v
	}
	a.st.mu.Unlock()

	for _, j := range jobs {
		prov := a.providers[j.provider]
		if prov == nil {
			continue
		}
		tok := ""
		if enc := tokens[j.provider]; enc != "" {
			tok, _ = decrypt(a.key, enc)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		ps, err := prov.Status(ctx, tok, j.pid)
		cancel()
		if err != nil {
			log.Printf("consulta pagamento %s: %v", j.ref, err)
			continue
		}
		switch ps.State {
		case "approved":
			if ps.Cents != j.cents || ps.Ref != j.ref || ps.Currency != "BRL" {
				log.Printf("pagamento %s divergente (valor/referência/moeda): marcado para revisão", j.ref)
				a.setStatus(j.ref, "review")
				continue
			}
			a.approve(j.ref)
		case "failed":
			a.setStatus(j.ref, "failed")
		}
	}
}

func (a *App) setStatus(ref, status string) {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	if p := a.st.S.Payments[ref]; p != nil && p.Status == "pending" {
		p.Status = status
		_ = a.st.save()
	}
}

func (a *App) approve(ref string) {
	a.st.mu.Lock()
	p := a.st.S.Payments[ref]
	// Só uma cobrança ainda pendente pode conceder acesso. Isso impede
	// que uma atualização atrasada sobrescreva estados failed/review.
	if p == nil || p.Status != "pending" {
		a.st.mu.Unlock()
		return
	}
	now := time.Now()
	p.Status = "approved"
	p.Paid = now
	if acc := a.st.S.Accounts[p.Username]; acc != nil {
		base := now
		if acc.Expiry.After(base) {
			base = acc.Expiry
		}
		acc.Expiry = base.Add(time.Duration(p.Days) * 24 * time.Hour)
	}
	if err := a.st.save(); err != nil {
		log.Printf("salvar estado: %v", err)
	}
	a.st.mu.Unlock()
	log.Printf("pagamento %s aprovado (%s)", ref, p.Username)
	a.reconcile()
}

// ---------- utilidades HTTP ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Header.Get("X-Requested-With") != "fetch" {
		fail(w, 400, "requisição inválida")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		fail(w, 400, "JSON inválido")
		return false
	}
	return true
}

func method(m string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != m {
			fail(w, 405, "método não permitido")
			return
		}
		h(w, r)
	}
}

func ipOf(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (a *App) macOf(r *http.Request) string {
	if a.dev {
		if v := normMAC(r.Header.Get("X-Dev-Mac")); v != "" {
			return v
		}
	}
	m, err := a.rt.MACFor(ipOf(r))
	if err != nil {
		log.Printf("mac: %v", err)
		return ""
	}
	return m
}

func (a *App) newSession(w http.ResponseWriter, r *http.Request, cookie, user string, admin bool, ttl time.Duration) {
	tok := randHex(24)
	a.smu.Lock()
	a.sessions[tok] = &session{user: user, admin: admin, exp: time.Now().Add(ttl)}
	a.smu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: tok, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: int(ttl.Seconds())})
}

func (a *App) getSession(r *http.Request, cookie string, admin bool) *session {
	c, err := r.Cookie(cookie)
	if err != nil {
		return nil
	}
	a.smu.Lock()
	defer a.smu.Unlock()
	s := a.sessions[c.Value]
	if s == nil || time.Now().After(s.exp) || s.admin != admin {
		return nil
	}
	return s
}

func (a *App) dropSession(r *http.Request, w http.ResponseWriter, cookie string) {
	if c, err := r.Cookie(cookie); err == nil {
		a.smu.Lock()
		delete(a.sessions, c.Value)
		a.smu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: "", Path: "/", Secure: r.TLS != nil, MaxAge: -1})
}

func (a *App) userFrom(r *http.Request) string {
	s := a.getSession(r, "ernesto_s", false)
	if s == nil {
		return ""
	}
	a.st.mu.Lock()
	acc := a.st.S.Accounts[s.user]
	ok := acc != nil && !acc.Blocked
	a.st.mu.Unlock()
	if !ok {
		return ""
	}
	return s.user
}

func (a *App) adminNet(r *http.Request) bool {
	ip := net.ParseIP(ipOf(r))
	if ip == nil {
		return false
	}
	for _, n := range a.cfg.AdminNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (a *App) adminSession(r *http.Request) *session {
	if !a.adminNet(r) { return nil }; return a.getSession(r, "ernesto_a", true)
}
const superAdminSessionUser = "__ernestonet_superadmin__"

func (a *App) isSuperAdmin(r *http.Request) bool { s:=a.adminSession(r); return s!=nil && s.user==superAdminSessionUser }
func (a *App) adminOnly(h http.HandlerFunc) http.HandlerFunc {
 return func(w http.ResponseWriter,r *http.Request) {
  if !a.adminNet(r) { fail(w,403,"acesso administrativo só pela rede interna"); return }
  if a.adminSession(r)==nil { fail(w,401,"faça login como administrador"); return }; h(w,r)
 }
}
func (a *App) canManageTargetAccount(r *http.Request, username string) bool {
	// Os handlers já estão protegidos por adminOnly; consultar a sessão diretamente
	// evita depender da rede novamente e mantém os handlers testáveis isoladamente.
	s := a.getSession(r, "ernesto_a", true)
	if s != nil && s.user == superAdminSessionUser {
		return true
	}
	key := strings.ToLower(strings.TrimSpace(username))
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	acc := a.st.S.Accounts[key]
	// Conta inexistente segue para o handler responder 404.
	return acc == nil || acc.Role != "moderator"
}

func (a *App) requireManageTargetAccount(w http.ResponseWriter, r *http.Request, username string) bool {
	if !a.canManageTargetAccount(r, username) {
		fail(w, 403, "somente o administrador principal pode administrar contas de moderadores")
		return false
	}
	return true
}

func (a *App) superAdminOnly(h http.HandlerFunc) http.HandlerFunc {
 return func(w http.ResponseWriter,r *http.Request) {
  if !a.adminNet(r) { fail(w,403,"acesso administrativo só pela rede interna"); return }
  if !a.isSuperAdmin(r) { fail(w,403,"somente o administrador principal pode realizar esta ação"); return }; h(w,r)
 }
}

func (a *App) routes() http.Handler {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, err := fs.ReadFile(sub, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(b)
		}
	}
	app := page("app.html")
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		app(w, r)
	})
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(sub))))
	mux.HandleFunc("/admin", func(w http.ResponseWriter, r *http.Request) {
		if !a.adminNet(r) {
			http.Error(w, "acesso administrativo só pela rede interna", 403)
			return
		}
		page("admin.html")(w, r)
	})

	mux.HandleFunc("/api/register", method("POST", a.apiRegister))
	mux.HandleFunc("/api/login", method("POST", a.apiLogin))
	mux.HandleFunc("/api/logout", method("POST", a.apiLogout))
	mux.HandleFunc("/api/account/delete", method("POST", a.apiAccountDelete))
	mux.HandleFunc("/api/me", method("GET", a.apiMe))
	mux.HandleFunc("/api/device/add", method("POST", a.apiDeviceAdd))
	mux.HandleFunc("/api/device/rename", method("POST", a.apiDeviceRename))
	mux.HandleFunc("/api/device/remove", method("POST", a.apiDeviceRemove))
	mux.HandleFunc("/api/pay", method("POST", a.apiPay))
	mux.HandleFunc("/api/pay/status", method("GET", a.apiPayStatus))

	mux.HandleFunc("/admin/login", method("POST", a.adminLogin))
	mux.HandleFunc("/admin/logout", method("POST", a.adminOnly(a.adminLogout)))
	mux.HandleFunc("/admin/api/overview", method("GET", a.adminOnly(a.adminOverview)))
	mux.HandleFunc("/admin/api/block", method("POST", a.adminOnly(a.adminBlock)))
	mux.HandleFunc("/admin/api/device/remove", method("POST", a.adminOnly(a.adminDeviceRemove)))
	mux.HandleFunc("/admin/api/device/decision", method("POST", a.adminOnly(a.adminDeviceDecision)))
	mux.HandleFunc("/admin/api/device/limit", method("POST", a.adminOnly(a.adminDeviceLimit)))
	mux.HandleFunc("/admin/api/device/block", method("POST", a.adminOnly(a.adminDeviceBlock)))
	mux.HandleFunc("/admin/api/grant", method("POST", a.adminOnly(a.adminGrant)))
	mux.HandleFunc("/admin/api/password", method("POST", a.adminOnly(a.adminPassword)))
	mux.HandleFunc("/admin/api/settings", method("POST", a.adminOnly(a.adminSettings)))
	mux.HandleFunc("/admin/api/test", method("POST", a.adminOnly(a.adminTest)))
	mux.HandleFunc("/admin/api/backup", method("GET", a.superAdminOnly(a.adminBackup)))
	mux.HandleFunc("/admin/api/promote", method("POST", a.superAdminOnly(a.adminPromote)))
	mux.HandleFunc("/admin/api/account/delete", method("POST", a.adminOnly(a.adminDeleteAccount)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

// ---------- API do cliente ----------

var (
	reUser  = regexp.MustCompile(`^[a-z0-9_.]{3,20}$`)
	reEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	reNon   = regexp.MustCompile(`\D`)
)

func (a *App) apiRegister(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Phone    string `json:"phone"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := strings.ToLower(strings.TrimSpace(in.Username))
	name := strings.TrimSpace(in.Name)
	phone := reNon.ReplaceAllString(in.Phone, "")
	email := strings.ToLower(strings.TrimSpace(in.Email))
	switch {
	case !reUser.MatchString(u):
		fail(w, 400, "Usuário: 3 a 20 caracteres (letras minúsculas, números, _ ou .)")
		return
	case len(name) < 3 || len(name) > 80:
		fail(w, 400, "Informe o nome completo")
		return
	case len(phone) < 10 || len(phone) > 13:
		fail(w, 400, "Telefone inválido (com DDD)")
		return
	case !reEmail.MatchString(email) || len(email) > 120:
		fail(w, 400, "E-mail inválido")
		return
	case len(in.Password) < 8 || len(in.Password) > 72:
		fail(w, 400, "A senha precisa ter de 8 a 72 caracteres")
		return
	}
	key := "reg:" + ipOf(r)
	if a.rl.blocked(key, 10, time.Hour) {
		fail(w, 429, "Muitas tentativas. Aguarde um pouco.")
		return
	}
	a.rl.fail(key)
	hash := hashPass(in.Password)
	a.st.mu.Lock()
	if _, ok := a.st.S.Accounts[u]; ok {
		a.st.mu.Unlock()
		fail(w, 409, "Esse usuário já existe")
		return
	}
	a.st.S.Accounts[u] = &Account{Username: u, Name: name, Phone: phone, Email: email, Pass: hash, DeviceLimit: 1, Created: time.Now()}
	err := a.st.save()
	a.st.mu.Unlock()
	if err != nil {
		log.Printf("salvar estado: %v", err)
		fail(w, 500, "Erro ao salvar o cadastro")
		return
	}
	a.afterLogin(w, r, u)
}

func (a *App) afterLogin(w http.ResponseWriter, r *http.Request, u string) {
	a.newSession(w, r, "ernesto_s", u, false, 12*time.Hour)
	if mac := a.macOf(r); mac != "" {
		_ = a.addDevice(u, mac, r.Header.Get("X-Device-ID"), r.Header.Get("X-Device-Name"))
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

var errLimit = errors.New("limite de aparelhos atingido")

func (a *App) addDevice(u, mac string, meta ...string) error {
	mac = normMAC(mac)
	if mac == "" {
		return errors.New("MAC inválido")
	}
	id, name := "", ""
	if len(meta) > 0 { id = strings.TrimSpace(meta[0]) }
	if len(meta) > 1 { name = strings.TrimSpace(meta[1]) }
	if len(id) > 80 { id = "" }
	if len(name) > 40 { name = name[:40] }
	now := time.Now()

	a.st.mu.Lock()
	acc := a.st.S.Accounts[u]
	if acc == nil {
		a.st.mu.Unlock()
		return errors.New("conta inexistente")
	}
	for i := range acc.Devices {
		d := &acc.Devices[i]
		if normMAC(d.MAC) != mac { continue }
		// O nome é definido na primeira identificação; depois só a ação explícita
		// de renomear pode alterá-lo. A consulta periódica não sobrescreve nomes.
		changed := false
		if d.Name == "" && name != "" { d.Name = name; changed = true }
		if d.Status == "" { d.Status = "approved"; changed = true }
		ownershipChanged := false
		for _, other := range a.st.S.Accounts {
			if other == acc { continue }
			keep := other.Devices[:0]
			for _, od := range other.Devices {
				if normMAC(od.MAC) != mac { keep = append(keep, od) }
			}
			if len(keep) != len(other.Devices) { ownershipChanged = true }
			other.Devices = keep
		}
		if !changed && !ownershipChanged {
			a.st.mu.Unlock()
			return nil
		}
		err := a.st.save()
		a.st.mu.Unlock()
		if err == nil { go a.reconcile() }
		return err
	}

	limit := acc.DeviceLimit
	if limit < 1 { limit = 1; acc.DeviceLimit = limit }
	if limit > 3 { limit = 3; acc.DeviceLimit = limit }
	approved := 0
	for _, d := range acc.Devices {
		if d.Status == "" || d.Status == "approved" { approved++ }
	}
	if len(acc.Devices) >= 3 {
		a.st.mu.Unlock()
		return errLimit
	}
	for _, other := range a.st.S.Accounts {
		if other == acc { continue }
		keep := other.Devices[:0]
		for _, od := range other.Devices {
			if normMAC(od.MAC) != mac { keep = append(keep, od) }
		}
		other.Devices = keep
	}
	status := "pending"
	approvedAt := time.Time{}
	if approved < limit {
		status = "approved"
		approvedAt = now
	}
	for _, d := range acc.Devices {
		if id != "" && d.ID == id && normMAC(d.MAC) != mac { id = ""; break }
	}
	if id == "" { id = randHex(16) }
	acc.Devices = append(acc.Devices, Device{
		ID: id, MAC: mac, Name: name, Status: status,
		Added: now, Requested: now, Approved: approvedAt,
	})
	err := a.st.save()
	a.st.mu.Unlock()
	if err == nil && status == "approved" { go a.reconcile() }
	return err
}

func (a *App) apiLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := strings.ToLower(strings.TrimSpace(in.Username))
	key := "login:" + ipOf(r)
	if a.rl.blocked(key, 10, 10*time.Minute) {
		fail(w, 429, "Muitas tentativas. Aguarde 10 minutos.")
		return
	}
	a.st.mu.Lock()
	acc := a.st.S.Accounts[u]
	hash := a.dummy
	blocked := false
	if acc != nil {
		hash = acc.Pass
		blocked = acc.Blocked
	}
	exists := acc != nil
	a.st.mu.Unlock()
	ok := checkPass(in.Password, hash) && exists
	if !ok {
		a.rl.fail(key)
		fail(w, 401, "Usuário ou senha inválidos")
		return
	}
	if blocked {
		fail(w, 403, "Conta bloqueada pelo administrador")
		return
	}
	a.rl.reset(key)
	a.afterLogin(w, r, u)
}

// apiAccountDelete permite ao próprio cliente encerrar sua conta após confirmação explícita no painel.
func (a *App) apiAccountDelete(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(w, r, &in) { return }
	u := a.userFrom(r)
	if u == "" { fail(w, 401, "faça login novamente"); return }
	if err := a.deleteAccount(u); err != nil { fail(w, 500, err.Error()); return }
	a.dropSession(r, w, "ernesto_s")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// deleteAccount remove a conta, pagamentos, benefícios temporários e sessões.
// A reconciliação remove os vínculos de acesso do MikroTik.
func (a *App) deleteAccount(username string) error {
	username = strings.ToLower(strings.TrimSpace(username))
	a.st.mu.Lock()
	acc := a.st.S.Accounts[username]
	if acc == nil { a.st.mu.Unlock(); return errors.New("conta não encontrada") }
	oldAccounts := make(map[string]*Account, len(a.st.S.Accounts))
	for k, v := range a.st.S.Accounts { oldAccounts[k] = v }
	oldPayments := make(map[string]*Payment, len(a.st.S.Payments))
	for k, v := range a.st.S.Payments { oldPayments[k] = v }
	oldWindows := make(map[string]time.Time, len(a.st.S.Windows))
	for k, v := range a.st.S.Windows { oldWindows[k] = v }
	oldLastWindow := make(map[string]time.Time, len(a.st.S.LastWindow))
	for k, v := range a.st.S.LastWindow { oldLastWindow[k] = v }
	oldDaily := make(map[string]CourtesyRecord, len(a.st.S.DailyCourtesy))
	for k, v := range a.st.S.DailyCourtesy { oldDaily[k] = v }
	devices := append([]Device(nil), acc.Devices...)
	delete(a.st.S.Accounts, username)
	for ref, p := range a.st.S.Payments { if p.Username == username { delete(a.st.S.Payments, ref) } }
	for _, d := range devices { delete(a.st.S.Windows, normMAC(d.MAC)); delete(a.st.S.LastWindow, normMAC(d.MAC)) }
	for key, record := range a.st.S.DailyCourtesy {
		if key == username || record.Username == username { delete(a.st.S.DailyCourtesy, key) }
	}
	if err := a.st.save(); err != nil {
		a.st.S.Accounts = oldAccounts
		a.st.S.Payments = oldPayments
		a.st.S.Windows = oldWindows
		a.st.S.LastWindow = oldLastWindow
		a.st.S.DailyCourtesy = oldDaily
		a.st.mu.Unlock()
		return errors.New("não foi possível salvar a exclusão da conta")
	}
	a.st.mu.Unlock()
	a.smu.Lock()
	for token, sess := range a.sessions { if sess.user == username { delete(a.sessions, token) } }
	a.smu.Unlock()
	go a.reconcile()
	return nil
}

func (a *App) adminDeleteAccount(w http.ResponseWriter, r *http.Request) {
	var in struct { Username string `json:"username"` }
	if !readJSON(w, r, &in) { return }
	u := strings.ToLower(strings.TrimSpace(in.Username))
	if u == "" { fail(w, 400, "cliente inválido"); return }
	if !a.requireManageTargetAccount(w, r, u) { return }
	if err := a.deleteAccount(u); err != nil {
		if err.Error() == "conta não encontrada" { fail(w, 404, err.Error()) } else { fail(w, 500, err.Error()) }
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) apiLogout(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(w, r, &in) {
		return
	}
	a.dropSession(r, w, "ernesto_s")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) apiMe(w http.ResponseWriter, r *http.Request) {
	u := a.userFrom(r)
	if u == "" {
		fail(w, 401, "faça login")
		return
	}
	mac := a.macOf(r)
	if mac != "" { _ = a.addDevice(u, mac, r.Header.Get("X-Device-ID"), r.Header.Get("X-Device-Name")) }
	now := time.Now()
	a.st.mu.Lock()
	acc := a.st.S.Accounts[u]
	devs := []map[string]any{}
	registered := false
	known := false
	for _, d := range acc.Devices {
		if d.MAC == mac {
			known = true
			if d.Status=="" || d.Status=="approved" { registered=true }
		}
		devs=append(devs,map[string]any{"id":d.ID,"mac":d.MAC,"name":d.Name,"status":d.Status,"added":d.Added,"requested":d.Requested,"approved":d.Approved,"current":d.MAC==mac})
	}
	planDays := a.st.S.Settings.PlanDays
	remaining := acc.Expiry.Sub(now)
	remainingPercent := 0.0
	if planDays > 0 && remaining > 0 {
		remainingPercent = float64(remaining) / float64(time.Duration(planDays)*24*time.Hour) * 100
		if remainingPercent > 100 { remainingPercent = 100 }
	}
	daysRemaining := int(remaining.Hours()/24)
	hoursRemaining := int(remaining.Hours()) % 24
	if daysRemaining < 0 { daysRemaining = 0 }; if hoursRemaining < 0 { hoursRemaining = 0 }
	resp := map[string]any{
		"username": acc.Username, "name": acc.Name, "active": acc.Expiry.After(now),
		"expiry": acc.Expiry, "devices": devs, "mac": mac, "registered": registered,
		"max": 3, "limit": acc.DeviceLimit, "price": a.st.S.Settings.PriceCents, "known":known,
		"days": planDays, "plan_name": "Plano de " + strconv.Itoa(planDays) + " dias",
		"days_remaining": daysRemaining, "hours_remaining": hoursRemaining,
		"remaining_percent": remainingPercent,
	}
	a.st.mu.Unlock()
	writeJSON(w, 200, resp)
}

func (a *App) apiDeviceAdd(w http.ResponseWriter, r *http.Request) {
	var in struct { ID string `json:"id"`; Name string `json:"name"` }
	if !readJSON(w,r,&in){return}
	u:=a.userFrom(r); if u=="" {fail(w,401,"faça login");return}
	mac:=a.macOf(r); if mac=="" {fail(w,400,"Não consegui identificar este aparelho");return}
	if err:=a.addDevice(u,mac,in.ID,in.Name); err!=nil {
		if errors.Is(err, errLimit) {
			fail(w, 409, "Limite de 3 aparelhos atingido. Remova um antes de cadastrar outro.")
			return
		}
		fail(w, 500, err.Error())
		return
	}
	status := "pending"
	a.st.mu.Lock()
	if acc:=a.st.S.Accounts[u]; acc!=nil {
		for _,d:=range acc.Devices { if d.MAC==mac { status=d.Status; if status=="" {status="approved"}; break } }
	}
	a.st.mu.Unlock()
	writeJSON(w, 200, map[string]string{"status":status})
}

// apiDeviceRename altera exclusivamente o nome do registro identificado pelo MAC.
func (a *App) apiDeviceRename(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MAC  string `json:"mac"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := a.userFrom(r)
	if u == "" {
		fail(w, 401, "faça login")
		return
	}
	if err := a.renameDevice(u, normMAC(in.MAC), strings.TrimSpace(in.ID), strings.TrimSpace(in.Name)); err != nil {
		switch {
		case errors.Is(err, errDeviceNotFound):
			fail(w, 404, "aparelho não encontrado nesta conta")
		case errors.Is(err, errDeviceIdentityMismatch):
			fail(w, 409, "a identificação do aparelho mudou; atualize a página e tente novamente")
		default:
			fail(w, 400, err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

var (
	errDeviceNotFound = errors.New("aparelho não encontrado")
	errDeviceIdentityMismatch = errors.New("identificação do aparelho não confere")
)

// renameDevice localiza o registro pelo MAC e valida o ID quando fornecido.
// Se houver MAC duplicado em dados antigos, o ID identifica a linha exata; sem
// ID inequívoco, a operação falha em vez de renomear o aparelho errado.
func (a *App) renameDevice(username, mac, id, name string) error {
	mac = normMAC(mac)
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if mac == "" { return errors.New("MAC inválido") }
	if name == "" { return errors.New("informe um nome para o aparelho") }
	if len([]rune(name)) > 40 { return errors.New("o nome do aparelho deve ter até 40 caracteres") }

	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	acc := a.st.S.Accounts[username]
	if acc == nil { return errors.New("conta não encontrada") }

	match := -1
	macMatches := 0
	for i := range acc.Devices {
		if normMAC(acc.Devices[i].MAC) != mac { continue }
		macMatches++
		if id != "" {
			if acc.Devices[i].ID == id { match = i; break }
		} else if match == -1 {
			match = i
		}
	}
	if match == -1 {
		if macMatches > 0 { return errDeviceIdentityMismatch }
		return errDeviceNotFound
	}
	if id == "" && macMatches > 1 { return errDeviceIdentityMismatch }

	d := &acc.Devices[match]
	oldName := d.Name
	d.Name = name
	if err := a.st.save(); err != nil {
		d.Name = oldName
		return errors.New("não foi possível salvar o nome do aparelho")
	}
	return nil
}

func (a *App) apiDeviceRemove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MAC string `json:"mac"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := a.userFrom(r)
	if u == "" {
		fail(w, 401, "faça login")
		return
	}
	if err:=a.removeDevice(u,normMAC(in.MAC));err!=nil{fail(w,400,err.Error());return}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) removeDevice(u, mac string) error {
	if mac == "" { return errors.New("MAC inválido") }
	a.st.mu.Lock()
	acc:=a.st.S.Accounts[u]
	if acc==nil { a.st.mu.Unlock(); return errors.New("conta não encontrada") }
	original:=append([]Device(nil),acc.Devices...)
	keep:=acc.Devices[:0]
	for _,d:=range acc.Devices { if d.MAC!=mac { keep=append(keep,d) } }
	if len(keep)==len(acc.Devices) { a.st.mu.Unlock(); return errors.New("aparelho não encontrado") }
	acc.Devices=keep
	err:=a.st.save()
	if err!=nil { acc.Devices=original }
	a.st.mu.Unlock()
	if err!=nil { return errors.New("não foi possível salvar a remoção do aparelho") }
	go a.reconcile()
	return nil
}

func (a *App) apiPay(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(w, r, &in) {
		return
	}
	u := a.userFrom(r)
	if u == "" {
		fail(w, 401, "faça login")
		return
	}
	mac := a.macOf(r)
	a.st.mu.Lock()
	acc := a.st.S.Accounts[u]
	registered := false
	for _, d := range acc.Devices {
		if mac != "" && d.MAC == mac && (d.Status == "" || d.Status == "approved") {
			registered = true
		}
	}
	set := a.st.S.Settings
	email, name := acc.Email, acc.Name
	a.st.mu.Unlock()
	if !registered {
		fail(w, 400, "Cadastre este aparelho na sua conta antes de pagar.")
		return
	}
	prov := a.providers[set.Provider]
	if prov == nil {
		fail(w, 503, "Pagamento indisponível. Fale com o administrador.")
		return
	}
	tok := ""
	if enc := set.Tokens[set.Provider]; enc != "" {
		tok, _ = decrypt(a.key, enc)
	}
	if tok == "" && prov.Name() != "mock" {
		fail(w, 503, "Pagamento ainda não configurado. Fale com o administrador.")
		return
	}
	key := "pay:" + u
	if a.rl.blocked(key, 8, time.Hour) {
		fail(w, 429, "Muitas cobranças geradas. Tente mais tarde.")
		return
	}
	a.rl.fail(key)
	ref := randHex(8)
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	ch, err := prov.Create(ctx, tok, set.PriceCents, ref, email, name, "Acesso a internet - "+strconv.Itoa(set.PlanDays)+" dias")
	if err != nil {
		log.Printf("criar cobrança: %v", err)
		fail(w, 502, "Não foi possível gerar o Pix agora. Tente novamente.")
		return
	}
	now := time.Now()
	windowMin := 0
	a.st.mu.Lock()
	a.st.S.Payments[ref] = &Payment{Ref: ref, Provider: prov.Name(), ProviderID: ch.ProviderID, Username: u, MAC: mac,
		Cents: set.PriceCents, Days: set.PlanDays, Status: "pending", Created: now}
	if acc := a.st.S.Accounts[u]; acc != nil && !acc.Expiry.After(now) && mac != "" {
		windowMin = grantDailyCourtesy(&a.st.S, u, mac, now)
	}
	if err := a.st.save(); err != nil {
		log.Printf("salvar estado: %v", err)
	}
	a.st.mu.Unlock()
	a.qmu.Lock()
	a.qr[ref] = ch
	a.qmu.Unlock()
	go a.reconcile()
	writeJSON(w, 200, map[string]any{"ref": ref, "qr_code": ch.QRCode, "qr_image": ch.QRImage,
		"cents": set.PriceCents, "window_min": windowMin})
}

func (a *App) apiPayStatus(w http.ResponseWriter, r *http.Request) {
	u := a.userFrom(r)
	if u == "" {
		fail(w, 401, "faça login")
		return
	}
	ref := r.URL.Query().Get("ref")
	status := ""
	a.st.mu.Lock()
	if p := a.st.S.Payments[ref]; p != nil && p.Username == u {
		status = p.Status
	}
	a.st.mu.Unlock()
	if status == "" {
		fail(w, 404, "cobrança não encontrada")
		return
	}
	writeJSON(w, 200, map[string]string{"status": status})
}

// ---------- API do administrador ----------

func (a *App) adminLogin(w http.ResponseWriter, r *http.Request) {
	if !a.adminNet(r) {
		fail(w, 403, "acesso administrativo só pela rede interna")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	key := "admin:" + ipOf(r)
	if a.rl.blocked(key, 5, 10*time.Minute) {
		fail(w, 429, "Muitas tentativas. Aguarde 10 minutos.")
		return
	}
	hu, hp := sha256.Sum256([]byte(in.Username)), sha256.Sum256([]byte(in.Password))
	wu, wp := sha256.Sum256([]byte(a.cfg.AdminUser)), sha256.Sum256([]byte(a.cfg.AdminPass))
	okU := subtle.ConstantTimeCompare(hu[:], wu[:]); okP := subtle.ConstantTimeCompare(hp[:], wp[:])
	if okU&okP==1 { a.rl.reset(key); a.newSession(w,r,"ernesto_a",superAdminSessionUser,true,8*time.Hour); writeJSON(w,200,map[string]any{"ok":true,"role":"admin"}); return }
	a.st.mu.Lock(); ac:=a.st.S.Accounts[strings.ToLower(strings.TrimSpace(in.Username))]
	valid:=ac!=nil && !ac.Blocked && ac.Role=="moderator" && checkPass(in.Password,ac.Pass); username:=""; if valid { username=ac.Username }; a.st.mu.Unlock()
	if !valid { a.rl.fail(key); fail(w,401,"Usuário ou senha inválidos"); return }
	a.rl.reset(key); a.newSession(w,r,"ernesto_a",username,true,8*time.Hour); writeJSON(w,200,map[string]any{"ok":true,"role":"moderator"})
}

func (a *App) adminLogout(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(w, r, &in) {
		return
	}
	a.dropSession(r, w, "ernesto_a")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) adminOverview(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	type accView struct {
		Username string    `json:"username"`
		Name     string    `json:"name"`
		Phone    string    `json:"phone"`
		Email    string    `json:"email"`
		Blocked  bool      `json:"blocked"`
		Active   bool      `json:"active"`
		Expiry   time.Time `json:"expiry"`
		Devices []Device `json:"devices"`
		DeviceLimit int `json:"device_limit"`
		PlanDays int `json:"plan_days"`
		Created time.Time `json:"created"`
		Role string `json:"role"`
	}
	accs := []accView{}
	pays := []*Payment{}
	a.st.mu.Lock()
	for _, ac := range a.st.S.Accounts {
		devs := append([]Device{}, ac.Devices...)
		accs = append(accs, accView{ac.Username, ac.Name, ac.Phone, ac.Email, ac.Blocked,
			!ac.Blocked && ac.Expiry.After(now), ac.Expiry, devs, ac.DeviceLimit, a.st.S.Settings.PlanDays, ac.Created, ac.Role})
	}
	// Somente cobranças ainda pendentes expiram visualmente após 60 minutos.
	// Pagamentos aprovados, failed e review permanecem no histórico sem limite.
	for _, p := range a.st.S.Payments {
		if !paymentVisibleInAdmin(p, now) {
			continue
		}
		cp := *p
		pays = append(pays, &cp)
	}
	set := a.st.S.Settings
	hasToken := set.Tokens[set.Provider] != ""
	courtesySnapshot := courtesyRecords(a.st.S.DailyCourtesy)
	accountByMAC := make(map[string]*Account)
	deviceNameByMAC := make(map[string]string)
	accountByUser := make(map[string]*Account)
	latestApprovedPayment := make(map[string]*Payment)
	latestPendingPayment := make(map[string]*Payment)
	for _, ac := range a.st.S.Accounts {
		accountByUser[ac.Username] = ac
		for _, d := range ac.Devices {
			accountByMAC[d.MAC] = ac
			if d.Name != "" { deviceNameByMAC[d.MAC] = d.Name }
		}
	}
	for _, p := range a.st.S.Payments {
		switch p.Status {
		case "approved":
			if old := latestApprovedPayment[p.Username]; old == nil || p.Created.After(old.Created) {
				latestApprovedPayment[p.Username] = p
			}
		case "pending":
			if old := latestPendingPayment[p.Username]; old == nil || p.Created.After(old.Created) {
				latestPendingPayment[p.Username] = p
			}
		}
	}
	a.st.mu.Unlock()
	sort.Slice(accs, func(i, j int) bool { return accs[i].Username < accs[j].Username })
	sort.Slice(pays, func(i, j int) bool { return pays[i].Created.After(pays[j].Created) })
	names := []string{}
	for n := range a.providers {
		names = append(names, n)
	}
	sort.Strings(names)

	connected := []map[string]any{}
	seenMAC := map[string]bool{}
	activeDevices, activeErrText, checkedAt := a.deviceStatusSnapshot()
	var activeErr error
	if activeErrText != "" { activeErr = errors.New(activeErrText) }
	if activeErr == nil {
		for _, d := range activeDevices {
			ac := accountByUser[d.Username]
			if ac == nil {
				ac = accountByMAC[d.MAC]
			}
			username, customerName := d.Username, "Não identificado"
			paymentState, expiry := "Conta não vinculada", time.Time{}
			if ac != nil {
				username, customerName, expiry = ac.Username, ac.Name, ac.Expiry
				approvedPay := latestApprovedPayment[ac.Username]
				pendingPay := latestPendingPayment[ac.Username]
				// Uma nova tentativa pendente não desfaz um Pix já aprovado
				// que sustenta o acesso atualmente válido.
				paymentState = connectedPaymentStatus(ac, approvedPay, pendingPay, now)
			}
			hostName := deviceNameByMAC[d.MAC]
			if hostName == "" { hostName = d.HostName }
			if hostName == "" { hostName = "Nome não informado pelo aparelho" }
			seenMAC[d.MAC] = true
			connected = append(connected, map[string]any{
				"username": username, "name": customerName, "mac": d.MAC,
				"ip": d.IP, "device_name": hostName, "uptime": d.Uptime,
				"payment_status": paymentState, "expiry": expiry,
				"connected": d.Connected, "connection_status": "Conectado",
			})
		}
		// Inclui também os aparelhos cadastrados que não aparecem no Hotspot:
		// eles ficam visíveis como desconectados, em vez de sumirem da tabela.
		for _, ac := range accountByUser {
			for _, dev := range ac.Devices {
				if seenMAC[dev.MAC] { continue }
				approvedPay := latestApprovedPayment[ac.Username]
				pendingPay := latestPendingPayment[ac.Username]
				hostName := dev.Name
				if hostName == "" { hostName = "Nome não informado pelo aparelho" }
				status := connectedPaymentStatus(ac, approvedPay, pendingPay, now)
				if dev.Status == "pending" { status = "Aparelho aguardando aprovação" }
				if dev.Status == "blocked" { status = "Aparelho bloqueado" }
				connected = append(connected, map[string]any{
					"username": ac.Username, "name": ac.Name, "mac": dev.MAC,
					"ip": "—", "device_name": hostName, "uptime": "—",
					"payment_status": status, "expiry": ac.Expiry,
					"connected": false, "connection_status": "Desconectado",
				})
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"connected_devices": connected, "connected_error": errorString(activeErr),
		"accounts": accs, "payments": pays,
		"settings": map[string]any{"provider": set.Provider, "has_token": hasToken, "price": set.PriceCents,
			"days": set.PlanDays, "providers": names},
		"max_devices": 3, "daily_courtesy": courtesySnapshot, "dev": a.dev,
		"current_role": func() string { if a.isSuperAdmin(r) { return "admin" }; return "moderator" }(),
		"connected_checked_at": checkedAt, "connected_check_interval_seconds": 15,
	})
}

func paymentVisibleInAdmin(p *Payment, now time.Time) bool {
	if p == nil {
		return false
	}
	return p.Status != "pending" || (!p.Created.Before(now.Add(-time.Hour)) && !p.Created.After(now))
}

func connectedPaymentStatus(ac *Account, approvedPay, pendingPay *Payment, now time.Time) string {
	switch {
	case ac == nil:
		return "Conta não vinculada"
	case ac.Blocked:
		return "Bloqueado"
	case ac.Expiry.After(now) && approvedPay != nil:
		return "Acesso ativo · Pix pago"
	case ac.Expiry.After(now):
		return "Acesso ativo · cortesia"
	case pendingPay != nil && pendingPay.Status == "pending" && !pendingPay.Created.Before(now.Add(-time.Hour)) && !pendingPay.Created.After(now):
		return "Pix pendente"
	default:
		return "Vencido"
	}
}

func grantDailyCourtesy(state *State, username, mac string, now time.Time) int {
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil { loc = time.FixedZone("BRT", -3*60*60) }
	day := now.In(loc).Format("2006-01-02")
	if state.DailyCourtesy == nil { state.DailyCourtesy = map[string]CourtesyRecord{} }
	key := username + "|" + day
	if _, ok := state.DailyCourtesy[key]; ok { return 0 }
	// Compatibilidade com o formato antigo, antes da migração do histórico.
	if previous, ok := state.DailyCourtesy[username]; ok && previous.Date == day { return 0 }
	until := now.Add(10*time.Minute)
	state.DailyCourtesy[key] = CourtesyRecord{Username:username, Date:day, MAC:mac, Granted:now, Until:until}
	if state.Windows == nil { state.Windows = map[string]time.Time{} }
	if state.LastWindow == nil { state.LastWindow = map[string]time.Time{} }
	state.Windows[mac] = until
	state.LastWindow[mac] = now
	return 10
}

func courtesyRecords(records map[string]CourtesyRecord) []CourtesyRecord {
	out:=make([]CourtesyRecord,0,len(records))
	for _,v:=range records {out=append(out,v)}
	sort.Slice(out,func(i,j int)bool{return out[i].Granted.After(out[j].Granted)})
	return out
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return "Não foi possível consultar as sessões do MikroTik: " + err.Error()
}

func (a *App) adminBlock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Blocked  bool   `json:"blocked"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !a.requireManageTargetAccount(w, r, in.Username) { return }
	a.st.mu.Lock()
	acc := a.st.S.Accounts[in.Username]
	if acc != nil {
		acc.Blocked = in.Blocked
		_ = a.st.save()
	}
	a.st.mu.Unlock()
	if acc == nil {
		fail(w, 404, "conta não encontrada")
		return
	}
	a.reconcile()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) adminDeviceRemove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		MAC      string `json:"mac"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !a.requireManageTargetAccount(w, r, in.Username) { return }
	if err:=a.removeDevice(in.Username,normMAC(in.MAC));err!=nil{fail(w,400,err.Error());return}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// days > 0 soma dias de acesso (cortesia); days == 0 corta o acesso agora.
func (a *App) adminDeviceDecision(w http.ResponseWriter,r *http.Request) {
	var in struct { Username string `json:"username"`; MAC string `json:"mac"`; Approve bool `json:"approve"` }
	if !readJSON(w,r,&in){return}; if !a.requireManageTargetAccount(w,r,in.Username) { return }; mac:=normMAC(in.MAC); if mac=="" {fail(w,400,"MAC inválido");return}
	a.st.mu.Lock(); acc:=a.st.S.Accounts[in.Username]
	if acc==nil {a.st.mu.Unlock();fail(w,404,"conta não encontrada");return}
	oldDevices:=append([]Device(nil),acc.Devices...)
	oldLimit:=acc.DeviceLimit
	found:=false
	for i:=range acc.Devices {d:=&acc.Devices[i];if d.MAC!=mac||d.Status!="pending"{continue};found=true
		if in.Approve {n:=0;for _,x:=range acc.Devices{if x.Status==""||x.Status=="approved"{n++}}
			if n>=3 {a.st.mu.Unlock();fail(w,409,"Limite máximo de 3 aparelhos atingido.");return}
			// Aprovar a solicitação também autoriza a vaga correspondente.
			// O administrador pode ajustar o limite manualmente depois.
			if n>=acc.DeviceLimit { acc.DeviceLimit=n+1 }
			d.Status="approved";d.Approved=time.Now()
		}else{acc.Devices=append(acc.Devices[:i],acc.Devices[i+1:]...)}
		break
	}
	if !found {a.st.mu.Unlock();fail(w,404,"solicitação não encontrada");return}
	if err:=a.st.save();err!=nil {
		acc.Devices=oldDevices
		acc.DeviceLimit=oldLimit
		a.st.mu.Unlock()
		fail(w,500,"Não foi possível salvar a decisão.")
		return
	}
	a.st.mu.Unlock()
	go a.reconcile()
	writeJSON(w,200,map[string]bool{"ok":true})
}

func (a *App) adminDeviceBlock(w http.ResponseWriter,r *http.Request) {
	var in struct { Username string `json:"username"`; MAC string `json:"mac"`; Blocked bool `json:"blocked"` }
	if !readJSON(w,r,&in){return}
	if !a.requireManageTargetAccount(w, r, in.Username) { return }
	mac:=normMAC(in.MAC);if mac==""{fail(w,400,"MAC inválido");return}
	a.st.mu.Lock()
	acc:=a.st.S.Accounts[in.Username]
	if acc==nil{a.st.mu.Unlock();fail(w,404,"conta não encontrada");return}
	found:=false
	for i:=range acc.Devices {
		d:=&acc.Devices[i]
		if d.MAC!=mac {continue}
		if d.Status=="pending" {a.st.mu.Unlock();fail(w,409,"Aparelho ainda aguarda aprovação ou recusa.");return}
		if in.Blocked {
			d.Status="blocked"
		} else {
			approved:=0
			for _,other:=range acc.Devices {if other.Status==""||other.Status=="approved"{approved++}}
			if approved>=acc.DeviceLimit || approved>=3 {a.st.mu.Unlock();fail(w,409,"Não há vaga autorizada disponível. Aumente o limite antes de desbloquear.");return}
			d.Status="approved";if d.Approved.IsZero(){d.Approved=time.Now()}
		}
		found=true
		break
	}
	if !found{a.st.mu.Unlock();fail(w,404,"aparelho não encontrado");return}
	err:=a.st.save()
	a.st.mu.Unlock()
	if err!=nil{fail(w,500,"Não foi possível salvar a alteração.");return}
	go a.reconcile()
	writeJSON(w,200,map[string]bool{"ok":true})
}

func (a *App) adminDeviceLimit(w http.ResponseWriter,r *http.Request) {
	var in struct {Username string `json:"username"`;Limit int `json:"limit"`}
	if !readJSON(w,r,&in){return};if !a.requireManageTargetAccount(w, r, in.Username) { return };if in.Limit<1||in.Limit>3{fail(w,400,"O limite deve ser entre 1 e 3.");return}
	a.st.mu.Lock();acc:=a.st.S.Accounts[in.Username];if acc==nil{a.st.mu.Unlock();fail(w,404,"conta não encontrada");return}
	n:=0;for _,d:=range acc.Devices{if d.Status==""||d.Status=="approved"{n++}}
	if in.Limit<n{a.st.mu.Unlock();fail(w,409,"Remova aparelhos autorizados antes de reduzir o limite.");return}
	oldLimit:=acc.DeviceLimit
	acc.DeviceLimit=in.Limit;err:=a.st.save()
	if err!=nil {acc.DeviceLimit=oldLimit}
	a.st.mu.Unlock();if err!=nil{fail(w,500,"erro ao salvar");return}
	writeJSON(w,200,map[string]bool{"ok":true})
}

func (a *App) adminGrant(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Days     int    `json:"days"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !a.requireManageTargetAccount(w, r, in.Username) { return }
	if in.Days < 0 || in.Days > 366 {
		fail(w, 400, "dias inválido")
		return
	}
	now := time.Now()
	a.st.mu.Lock()
	acc := a.st.S.Accounts[in.Username]
	if acc != nil {
		if in.Days == 0 {
			acc.Expiry = now
		} else {
			base := now
			if acc.Expiry.After(base) {
				base = acc.Expiry
			}
			acc.Expiry = base.Add(time.Duration(in.Days) * 24 * time.Hour)
		}
		_ = a.st.save()
	}
	a.st.mu.Unlock()
	if acc == nil {
		fail(w, 404, "conta não encontrada")
		return
	}
	a.reconcile()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) adminPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !a.requireManageTargetAccount(w, r, in.Username) { return }
	if len(in.Password) < 8 || len(in.Password) > 72 {
		fail(w, 400, "A senha precisa ter de 8 a 72 caracteres")
		return
	}
	hash := hashPass(in.Password)
	a.st.mu.Lock()
	acc := a.st.S.Accounts[in.Username]
	if acc != nil {
		acc.Pass = hash
		_ = a.st.save()
	}
	a.st.mu.Unlock()
	if acc == nil {
		fail(w, 404, "conta não encontrada")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) adminSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Token    string `json:"token"`
		Price    int    `json:"price"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if a.providers[in.Provider] == nil {
		fail(w, 400, "provedor desconhecido")
		return
	}
	if in.Price < 100 || in.Price > 100000 {
		fail(w, 400, "preço fora do permitido (R$ 1,00 a R$ 1.000,00)")
		return
	}
	enc := ""
	if tok := strings.TrimSpace(in.Token); tok != "" {
		var err error
		if enc, err = encrypt(a.key, tok); err != nil {
			fail(w, 500, "erro ao proteger o token")
			return
		}
	}
	a.st.mu.Lock()
	a.st.S.Settings.Provider = in.Provider
	a.st.S.Settings.PriceCents = in.Price
	if enc != "" {
		a.st.S.Settings.Tokens[in.Provider] = enc
	}
	err := a.st.save()
	a.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "erro ao salvar")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) adminTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		Token    string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	prov := a.providers[in.Provider]
	if prov == nil {
		fail(w, 400, "provedor desconhecido")
		return
	}
	tok := strings.TrimSpace(in.Token)
	if tok == "" {
		a.st.mu.Lock()
		enc := a.st.S.Settings.Tokens[in.Provider]
		a.st.mu.Unlock()
		if enc != "" {
			tok, _ = decrypt(a.key, enc)
		}
	}
	if tok == "" && prov.Name() != "mock" {
		fail(w, 400, "informe o token")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	msg, err := prov.Test(ctx, tok)
	if err != nil {
		// Não devolve detalhes crus da API do provedor para o navegador.
		log.Printf("teste Mercado Pago: %v", err)
		fail(w, 502, "Não foi possível validar o Access Token. Confira a credencial e tente novamente.")
		return
	}
	writeJSON(w, 200, map[string]string{"message": msg})
}

func (a *App) adminPromote(w http.ResponseWriter, r *http.Request) {
 var in struct { Username string `json:"username"`; Promote bool `json:"promote"` }
 if !readJSON(w,r,&in){return}; u:=strings.ToLower(strings.TrimSpace(in.Username))
 a.st.mu.Lock(); defer a.st.mu.Unlock(); ac:=a.st.S.Accounts[u]
 if ac==nil { fail(w,404,"cliente não encontrado"); return }
 if in.Promote { ac.Role="moderator" } else {
  if ac.Role!="moderator" { fail(w,409,"este usuário não é moderador"); return }; ac.Role=""
  a.smu.Lock(); for token,sess:=range a.sessions { if sess.admin && sess.user==u { delete(a.sessions,token) } }; a.smu.Unlock()
 }
 if err:=a.st.save();err!=nil { fail(w,500,"não foi possível salvar a alteração"); return }; writeJSON(w,200,map[string]bool{"ok":true})
}
func (a *App) adminBackup(w http.ResponseWriter, r *http.Request) {
	a.st.mu.Lock()
	b, err := json.MarshalIndent(&a.st.S, "", " ")
	a.st.mu.Unlock()
	if err != nil {
		fail(w, 500, "erro")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="ernestonet-backup-`+time.Now().Format("2006-01-02")+`.json"`)
	_, _ = w.Write(b)
}
