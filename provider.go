package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Charge struct {
	ProviderID string
	QRCode     string // Pix copia e cola
	QRImage    string // PNG em base64 (pode ser vazio)
}

type PayStatus struct {
	State    string // pending | approved | failed
	Cents    int
	Ref      string
	Currency string
}

// Provider é tudo que um gateway precisa implementar.
// Para adicionar outro (Efí, Asaas...), crie um arquivo com estes 4 métodos
// e registre em main() no mapa a.providers.
type Provider interface {
	Name() string
	Create(ctx context.Context, token string, cents int, ref, email, name, desc string) (Charge, error)
	Status(ctx context.Context, token, id string) (PayStatus, error)
	Test(ctx context.Context, token string) (string, error)
}

// ---------- Mercado Pago (Pix) ----------

type MercadoPago struct{ c *http.Client }

func (m *MercadoPago) Name() string { return "mercadopago" }

func (m *MercadoPago) call(ctx context.Context, token, method, path, idem string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.mercadopago.com"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("X-Idempotency-Key", idem)
	}
	resp, err := m.c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		// Não repassa o corpo do Mercado Pago: ele pode conter dados da cobrança
		// ou detalhes internos que não devem aparecer na interface nem nos logs.
		return fmt.Errorf("mercadopago HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

func (m *MercadoPago) Create(ctx context.Context, token string, cents int, ref, email, name, desc string) (Charge, error) {
	first := ""
	if f := strings.Fields(name); len(f) > 0 {
		first = f[0]
	}
	body := map[string]any{
		"transaction_amount": float64(cents) / 100,
		"description":        desc,
		"payment_method_id":  "pix",
		"external_reference": ref,
		"payer":              map[string]any{"email": email, "first_name": first},
	}
	var out struct {
		ID     json.Number `json:"id"`
		Status string      `json:"status"`
		POI    struct {
			TD struct {
				QRCode string `json:"qr_code"`
				QRB64  string `json:"qr_code_base64"`
			} `json:"transaction_data"`
		} `json:"point_of_interaction"`
	}
	if err := m.call(ctx, token, "POST", "/v1/payments", ref, body, &out); err != nil {
		return Charge{}, err
	}
	id := out.ID.String()
	if id == "" || id == "0" || out.POI.TD.QRCode == "" {
		return Charge{}, fmt.Errorf("mercadopago: resposta sem QR Pix")
	}
	return Charge{ProviderID: id, QRCode: out.POI.TD.QRCode, QRImage: out.POI.TD.QRB64}, nil
}

func (m *MercadoPago) Status(ctx context.Context, token, id string) (PayStatus, error) {
	var out struct {
		Status string  `json:"status"`
		Amount float64 `json:"transaction_amount"`
		Cur    string  `json:"currency_id"`
		Ref    string  `json:"external_reference"`
	}
	if err := m.call(ctx, token, "GET", "/v1/payments/"+id, "", nil, &out); err != nil {
		return PayStatus{}, err
	}
	st := "pending"
	switch out.Status {
	case "approved":
		st = "approved"
	case "rejected", "cancelled", "refunded", "charged_back":
		st = "failed"
	}
	return PayStatus{State: st, Cents: int(math.Round(out.Amount * 100)), Ref: out.Ref, Currency: out.Cur}, nil
}

func (m *MercadoPago) Test(ctx context.Context, token string) (string, error) {
	var out struct {
		Nickname string `json:"nickname"`
		Email    string `json:"email"`
	}
	if err := m.call(ctx, token, "GET", "/users/me", "", nil, &out); err != nil {
		return "", err
	}
	return "Conectado: " + out.Nickname + " " + out.Email, nil
}

// ---------- Gateway falso (só aparece no modo de teste local) ----------

type mockCharge struct {
	created time.Time
	cents   int
	ref     string
}

type MockProvider struct {
	mu sync.Mutex
	m  map[string]mockCharge
}

func NewMockProvider() *MockProvider { return &MockProvider{m: map[string]mockCharge{}} }

func (p *MockProvider) Name() string { return "mock" }

func (p *MockProvider) Create(ctx context.Context, token string, cents int, ref, email, name, desc string) (Charge, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m[ref] = mockCharge{created: time.Now(), cents: cents, ref: ref}
	return Charge{ProviderID: ref, QRCode: "00020126MOCKPIX" + ref}, nil
}

func (p *MockProvider) Status(ctx context.Context, token, id string) (PayStatus, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.m[id]
	if !ok {
		return PayStatus{State: "pending"}, nil
	}
	st := "pending"
	if time.Since(c.created) > 6*time.Second {
		st = "approved"
	}
	return PayStatus{State: st, Cents: c.cents, Ref: c.ref, Currency: "BRL"}, nil
}

func (p *MockProvider) Test(ctx context.Context, token string) (string, error) {
	return "Gateway de teste (sem dinheiro real)", nil
}
