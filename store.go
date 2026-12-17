package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Device struct {
	ID        string    `json:"id"`
	MAC       string    `json:"mac"`
	Name      string    `json:"name"`
	Status    string    `json:"status"` // approved | pending
	Added     time.Time `json:"added"`
	Requested time.Time `json:"requested"`
	Approved  time.Time `json:"approved"`
}

type Account struct {
	Username string    `json:"username"`
	Name     string    `json:"name"`
	Phone    string    `json:"phone"`
	Email    string    `json:"email"`
	Pass     string    `json:"pass"`
	Blocked  bool      `json:"blocked"`
	Role     string    `json:"role,omitempty"`
	Expiry   time.Time `json:"expiry"`
	Devices     []Device  `json:"devices"`
	DeviceLimit int       `json:"device_limit"`
	Created     time.Time `json:"created"`
}

type Payment struct {
	Ref        string    `json:"ref"`
	Provider   string    `json:"provider"`
	ProviderID string    `json:"provider_id"`
	Username   string    `json:"username"`
	MAC        string    `json:"mac"`
	Cents      int       `json:"cents"`
	Days       int       `json:"days"`
	Status     string    `json:"status"` // pending | approved | failed | review
	Created    time.Time `json:"created"`
	Paid       time.Time `json:"paid"`
}

type Settings struct {
	Provider   string            `json:"provider"`
	Tokens     map[string]string `json:"tokens"` // criptografados, um por provedor
	PriceCents int               `json:"price_cents"`
	PlanDays   int               `json:"plan_days"`
}

type CourtesyRecord struct {
	Username string    `json:"username"`
	Date     string    `json:"date"`
	MAC      string    `json:"mac"`
	Granted  time.Time `json:"granted"`
	Until    time.Time `json:"until"`
}

type State struct {
	Accounts      map[string]*Account  `json:"accounts"`
	Payments      map[string]*Payment  `json:"payments"`
	Settings      Settings             `json:"settings"`
	Windows       map[string]time.Time `json:"windows"`
	LastWindow    map[string]time.Time `json:"last_window"`
	DailyCourtesy map[string]CourtesyRecord `json:"daily_courtesy"`
}

type Store struct {
	mu   sync.Mutex
	path string
	S    State
}

func OpenStore(path string, defPrice, defDays int) (*Store, error) {
	st := &Store{path: path}
	migrated := false
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data, err = os.ReadFile(path + ".bak")
	}
	if err == nil {
		if e := json.Unmarshal(data, &st.S); e != nil {
			return nil, fmt.Errorf("estado corrompido (%s): %w", path, e)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if st.S.Accounts == nil {
		st.S.Accounts = map[string]*Account{}
	}
	if st.S.Payments == nil {
		st.S.Payments = map[string]*Payment{}
	}
	if st.S.Windows == nil {
		st.S.Windows = map[string]time.Time{}
	}
	if st.S.LastWindow == nil {
		st.S.LastWindow = map[string]time.Time{}
	}
	if st.S.DailyCourtesy == nil {
		st.S.DailyCourtesy = map[string]CourtesyRecord{}
	} else {
		// Migra o registro antigo (uma entrada por usuário) para histórico
		// imutável por usuário/data, sem perder a última cortesia já concedida.
		for key, record := range st.S.DailyCourtesy {
			if record.Username != "" && record.Date != "" && key == record.Username {
				delete(st.S.DailyCourtesy, key)
				st.S.DailyCourtesy[record.Username+"|"+record.Date] = record
				migrated = true
			}
		}
	}
	// Migração aditiva: contas antigas mantêm capacidade suficiente para
	// os aparelhos que já estavam cadastrados; contas sem aparelhos começam em 1.
	for _, acc := range st.S.Accounts {
		if acc.DeviceLimit < 1 {
			acc.DeviceLimit = len(acc.Devices)
			if acc.DeviceLimit < 1 { acc.DeviceLimit = 1 }
			if acc.DeviceLimit > 3 { acc.DeviceLimit = 3 }
			migrated = true
		}
		for i := range acc.Devices {
			d := &acc.Devices[i]
			if d.ID == "" { d.ID = randHex(16); migrated = true }
			if d.Status == "" { d.Status = "approved"; migrated = true }
			if d.Added.IsZero() { d.Added = acc.Created; migrated = true }
			if d.Status == "approved" && d.Approved.IsZero() { d.Approved = d.Added; migrated = true }
		}
	}
	if st.S.Settings.Tokens == nil {
		st.S.Settings.Tokens = map[string]string{}
	}
	if st.S.Settings.Provider == "" {
		st.S.Settings.Provider = "mercadopago"
	}
	if st.S.Settings.PriceCents <= 0 {
		st.S.Settings.PriceCents = defPrice
	}
	if st.S.Settings.PlanDays <= 0 {
		st.S.Settings.PlanDays = defDays
	}
	if migrated {
		if err := st.save(); err != nil { return nil, fmt.Errorf("salvar migração do estado: %w", err) }
	}
	return st, nil
}

// save grava o estado de forma atômica. Chamar com s.mu travado.
// Só é chamado quando algo muda (cadastro, pagamento, bloqueio...), para poupar a flash.
func (s *Store) save() error {
	b, err := json.MarshalIndent(&s.S, "", " ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if _, err := os.Stat(s.path); err == nil {
		_ = os.Rename(s.path, s.path+".bak")
	}
	return os.Rename(tmp, s.path)
}

// ---------- senha (PBKDF2-HMAC-SHA256, só biblioteca padrão) ----------

const pbkdfIter = 100000

func pbkdf2(pw, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, pw)
	hLen := prf.Size()
	n := (keyLen + hLen - 1) / hLen
	var dk []byte
	for b := 1; b <= n; b++ {
		prf.Reset()
		prf.Write(salt)
		prf.Write([]byte{byte(b >> 24), byte(b >> 16), byte(b >> 8), byte(b)})
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func hashPass(pw string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	dk := pbkdf2([]byte(pw), salt, pbkdfIter, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdfIter, hex.EncodeToString(salt), hex.EncodeToString(dk))
}

func checkPass(pw, stored string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2" {
		return false
	}
	it, err := strconv.Atoi(p[1])
	if err != nil || it < 1 || it > 5000000 {
		return false
	}
	salt, err := hex.DecodeString(p[2])
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(p[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2([]byte(pw), salt, it, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------- criptografia do token do gateway (AES-256-GCM) ----------

func encrypt(key []byte, plain string) (string, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func decrypt(key []byte, enc string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	if len(raw) < g.NonceSize() {
		return "", errors.New("dado cifrado inválido")
	}
	out, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
