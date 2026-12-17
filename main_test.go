package main

import (
	"errors"
	"net"
	"net/http"
	"encoding/hex"
	"os"
	"path/filepath"
	"net/http/httptest"
	"strings"
	"strconv"
	"testing"
	"time"
)

func TestPBKDF2Vector(t *testing.T) {
	// vetor gerado com a implementação de referência (hashlib.pbkdf2_hmac)
	got := hex.EncodeToString(pbkdf2([]byte("senha123"), []byte("0123456789abcdef"), 1000, 32))
	want := "9f3d9b7f1733a8c85fa5d8ce3b390d6061fb0909a8651054687461a626954374"
	if got != want {
		t.Fatalf("pbkdf2 = %s, esperado %s", got, want)
	}
}

func TestPassword(t *testing.T) {
	h := hashPass("minha-senha-forte")
	if !checkPass("minha-senha-forte", h) {
		t.Fatal("senha correta rejeitada")
	}
	if checkPass("outra-senha", h) {
		t.Fatal("senha errada aceita")
	}
	if checkPass("x", "lixo") {
		t.Fatal("hash inválido aceito")
	}
}

func TestCrypto(t *testing.T) {
	key := make([]byte, 32)
	enc, err := encrypt(key, "APP_USR-token-secreto")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := decrypt(key, enc)
	if err != nil || dec != "APP_USR-token-secreto" {
		t.Fatalf("ida e volta falhou: %q %v", dec, err)
	}
	other := make([]byte, 32)
	other[0] = 1
	if _, err := decrypt(other, enc); err == nil {
		t.Fatal("chave errada deveria falhar")
	}
}

func TestNormMAC(t *testing.T) {
	if normMAC("aa:bb:cc:00:11:22") != "AA:BB:CC:00:11:22" {
		t.Fatal("normalização falhou")
	}
	for _, bad := range []string{"", "aa-bb-cc-00-11-22", "AA:BB:CC:00:11", "ZZ:BB:CC:00:11:22"} {
		if normMAC(bad) != "" {
			t.Fatalf("%q deveria ser inválido", bad)
		}
	}
}

func TestTLSConfigOptionalAndPaired(t *testing.T) {
 t.Setenv("ADMIN_PASS", "senha-admin-segura")
 t.Setenv("SECRET_KEY", "chave-de-teste-com-mais-de-16")
 t.Setenv("ROUTER_URL", "")
 t.Setenv("TLS_CERT_FILE", "")
 t.Setenv("TLS_KEY_FILE", "")
 cfg, err := loadConfig()
 if err != nil { t.Fatalf("HTTP legado deveria continuar válido sem TLS: %v", err) }
 if cfg.Listen != ":8080" || cfg.TLSCertFile != "" || cfg.TLSKeyFile != "" { t.Fatalf("padrões inesperados: %+v", cfg) }
 t.Setenv("TLS_CERT_FILE", "/tmp/certificado-ausente")
 if _, err := loadConfig(); err == nil { t.Fatal("configuração com apenas certificado deve falhar") }
}

func TestTLSConfigAcceptsMountedFiles(t *testing.T) {
 dir := t.TempDir()
 cert := filepath.Join(dir, "tls.crt")
 key := filepath.Join(dir, "tls.key")
 if err := os.WriteFile(cert, []byte("cert de teste"), 0600); err != nil { t.Fatal(err) }
 if err := os.WriteFile(key, []byte("chave de teste"), 0600); err != nil { t.Fatal(err) }
 t.Setenv("ADMIN_PASS", "senha-admin-segura")
 t.Setenv("SECRET_KEY", "chave-de-teste-com-mais-de-16")
 t.Setenv("ROUTER_URL", "")
 t.Setenv("TLS_CERT_FILE", cert)
 t.Setenv("TLS_KEY_FILE", key)
 t.Setenv("TLS_ADDR", ":8443")
 cfg, err := loadConfig()
 if err != nil { t.Fatalf("arquivos montados deveriam ser aceitos: %v", err) }
 if cfg.TLSAddr != ":8443" || cfg.TLSCertFile != cert || cfg.TLSKeyFile != key { t.Fatalf("configuração TLS inesperada: %+v", cfg) }
}


func TestDeviceApprovalRespectsConfiguredLimitAndAllowsThirdByRequest(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["cliente"] = &Account{Username:"cliente", DeviceLimit:2}
	a := &App{st:st, rt:NewMockRouter()}
	macs := []string{"AA:BB:CC:00:00:01","AA:BB:CC:00:00:02","AA:BB:CC:00:00:03"}
	for i, mac := range macs {
		if err := a.addDevice("cliente",mac,"device-"+string(rune('1'+i)),"Aparelho"); err != nil { t.Fatalf("add device %d: %v",i+1,err) }
	}
	acc:=st.S.Accounts["cliente"]
	if len(acc.Devices)!=3 {t.Fatalf("got %d devices, want 3",len(acc.Devices))}
	if acc.Devices[0].Status!="approved" || acc.Devices[1].Status!="approved" {t.Fatalf("first two devices should be approved: %#v",acc.Devices)}
	if acc.Devices[2].Status!="pending" {t.Fatalf("third requested device must wait for approval: %#v",acc.Devices[2])}
	if err:=a.addDevice("cliente","AA:BB:CC:00:00:04","device-4","Quarto"); err!=errLimit {t.Fatalf("fourth device error=%v, want errLimit",err)}
}

func TestUnconfiguredAccountStartsWithOneAuthorizedDevice(t *testing.T) {
 st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
 if err != nil { t.Fatal(err) }
 st.S.Accounts["cliente"] = &Account{Username:"cliente"}
 a := &App{st:st, rt:NewMockRouter()}
 if err := a.addDevice("cliente", "AA:BB:CC:00:00:01", "browser-1", "Celular"); err != nil { t.Fatal(err) }
 if err := a.addDevice("cliente", "AA:BB:CC:00:00:02", "browser-2", "Notebook"); err != nil { t.Fatal(err) }
 devices := st.S.Accounts["cliente"].Devices
 if devices[0].Status != "approved" || devices[1].Status != "pending" {
  t.Fatalf("first device must be approved and second pending: %#v", devices)
 }
 if st.S.Accounts["cliente"].DeviceLimit != 1 { t.Fatalf("device limit=%d, want 1", st.S.Accounts["cliente"].DeviceLimit) }
}

func TestLegacyDevicesArePreservedDuringMigration(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"state.json")
	legacy:=`{"accounts":{"cliente":{"username":"cliente","devices":[{"mac":"AA:BB:CC:00:00:01"},{"mac":"AA:BB:CC:00:00:02"}]}}}`
	if err:=os.WriteFile(path,[]byte(legacy),0600);err!=nil{t.Fatal(err)}
	st,err:=OpenStore(path,1500,30);if err!=nil{t.Fatal(err)}
	acc:=st.S.Accounts["cliente"]
	if acc.DeviceLimit!=2 {t.Fatalf("legacy limit=%d, want 2",acc.DeviceLimit)}
	if len(acc.Devices)!=2 || acc.Devices[0].Status!="approved" || acc.Devices[1].Status!="approved" {t.Fatalf("legacy devices not preserved: %#v",acc.Devices)}
	firstID:=acc.Devices[0].ID
	reloaded,err:=OpenStore(path,1500,30);if err!=nil{t.Fatal(err)}
	if reloaded.S.Accounts["cliente"].Devices[0].ID!=firstID{t.Fatal("migrated device ID was not persisted across restart")}
}


func TestDailyCourtesyOncePerBrasiliaDay(t *testing.T) {
	state:=&State{}
	first:=time.Date(2026,12,17,12,0,0,0,time.FixedZone("BRT",-3*60*60))
	if got:=grantDailyCourtesy(state,"cliente","AA:BB:CC:00:00:01",first);got!=10{t.Fatalf("first courtesy=%d, want 10",got)}
	if got:=grantDailyCourtesy(state,"cliente","AA:BB:CC:00:00:02",first.Add(5*time.Minute));got!=0{t.Fatalf("second same-day courtesy=%d, want 0",got)}
	if !state.Windows["AA:BB:CC:00:00:02"].IsZero(){t.Fatal("second MAC must not receive a renewed courtesy window")}
	nextDay:=first.Add(24*time.Hour)
	if got:=grantDailyCourtesy(state,"cliente","AA:BB:CC:00:00:02",nextDay);got!=10{t.Fatalf("next-day courtesy=%d, want 10",got)}
	if state.DailyCourtesy["cliente|2026-12-18"].Date!="2026-12-18"{t.Fatalf("next-day record missing: %#v",state.DailyCourtesy)}
}


func TestLegacyAccountWithoutDevicesDefaultsToOne(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"state.json")
	legacy:=`{"accounts":{"cliente":{"username":"cliente","devices":[]}}}`
	if err:=os.WriteFile(path,[]byte(legacy),0600);err!=nil{t.Fatal(err)}
	st,err:=OpenStore(path,1500,30);if err!=nil{t.Fatal(err)}
	if got:=st.S.Accounts["cliente"].DeviceLimit;got!=1{t.Fatalf("legacy empty account limit=%d, want 1",got)}
}

func TestDailyCourtesyHistoryKeepsMultipleDays(t *testing.T) {
	state:=&State{}
	day1:=time.Date(2026,12,17,12,0,0,0,time.FixedZone("BRT",-3*60*60))
	day2:=day1.Add(24*time.Hour)
	grantDailyCourtesy(state,"cliente","AA:BB:CC:00:00:01",day1)
	grantDailyCourtesy(state,"cliente","AA:BB:CC:00:00:02",day2)
	if len(state.DailyCourtesy)!=2{t.Fatalf("history has %d records, want 2",len(state.DailyCourtesy))}
}


func TestBrowserIDCannotTransferDeviceAuthorization(t *testing.T) {
	st,err:=OpenStore(filepath.Join(t.TempDir(),"state.json"),1500,30);if err!=nil{t.Fatal(err)}
	st.S.Accounts["cliente"]=&Account{Username:"cliente",DeviceLimit:1}
	a:=&App{st:st,rt:NewMockRouter()}
	if err:=a.addDevice("cliente","AA:BB:CC:00:00:01","browser-id","Celular");err!=nil{t.Fatal(err)}
	if err:=a.addDevice("cliente","AA:BB:CC:00:00:02","browser-id","Celular");err!=nil{t.Fatal(err)}
	devices:=st.S.Accounts["cliente"].Devices
	if len(devices)!=2{t.Fatalf("got %d devices, want 2",len(devices))}
	if devices[0].MAC!="AA:BB:CC:00:00:01" || devices[0].Status!="approved"{t.Fatalf("original authorization changed: %#v",devices[0])}
	if devices[1].MAC!="AA:BB:CC:00:00:02" || devices[1].Status!="pending"{t.Fatalf("new MAC must remain pending: %#v",devices[1])}
	if devices[0].ID==devices[1].ID{t.Fatal("browser-supplied ID must not be reused for a different MAC")}
}


func TestAdminApprovalGrantsRequestedDeviceSlot(t *testing.T) {
	st,err:=OpenStore(filepath.Join(t.TempDir(),"state.json"),1500,30);if err!=nil{t.Fatal(err)}
	st.S.Accounts["cliente"]=&Account{Username:"cliente",DeviceLimit:1,Devices:[]Device{
		{ID:"one",MAC:"AA:BB:CC:00:00:01",Status:"approved"},
		{ID:"two",MAC:"AA:BB:CC:00:00:02",Status:"pending"},
	}}
	a:=&App{st:st,rt:NewMockRouter()}
	body:=`{"username":"cliente","mac":"AA:BB:CC:00:00:02","approve":true}`
	req:=httptest.NewRequest("POST","/admin/api/device/decision",strings.NewReader(body))
	req.Header.Set("X-Requested-With","fetch")
	rec:=httptest.NewRecorder()
	a.adminDeviceDecision(rec,req)
	if rec.Code!=200{t.Fatalf("approval status=%d body=%s",rec.Code,rec.Body.String())}
	acc:=st.S.Accounts["cliente"]
	if acc.DeviceLimit!=2{t.Fatalf("limit after approval=%d, want 2",acc.DeviceLimit)}
	if acc.Devices[1].Status!="approved"{t.Fatalf("device status=%s, want approved",acc.Devices[1].Status)}
}


func TestReconcileOnlyBindsApprovedDevices(t *testing.T) {
	st,err:=OpenStore(filepath.Join(t.TempDir(),"state.json"),1500,30);if err!=nil{t.Fatal(err)}
	st.S.Accounts["cliente"]=&Account{Username:"cliente",DeviceLimit:3,Expiry:time.Now().Add(24*time.Hour),Devices:[]Device{
		{MAC:"AA:BB:CC:00:00:01",Status:"approved"},
		{MAC:"AA:BB:CC:00:00:02",Status:"pending"},
		{MAC:"AA:BB:CC:00:00:03",Status:"blocked"},
	}}
	router:=NewMockRouter()
	a:=&App{st:st,rt:router}
	a.reconcile()
	bindings,err:=router.ListBindings();if err!=nil{t.Fatal(err)}
	if len(bindings)!=1{t.Fatalf("got %d bindings, want only approved device",len(bindings))}
	if bindings[0].MAC!="AA:BB:CC:00:00:01"{t.Fatalf("unexpected binding: %#v",bindings[0])}
}


func TestLegacyCourtesyRecordMigratesWithoutLoss(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"state.json")
	legacy:=`{"accounts":{},"daily_courtesy":{"cliente":{"username":"cliente","date":"2026-12-17","mac":"AA:BB:CC:00:00:01","granted":"2026-12-17T12:00:00Z","until":"2026-12-17T12:10:00Z"}}}`
	if err:=os.WriteFile(path,[]byte(legacy),0600);err!=nil{t.Fatal(err)}
	st,err:=OpenStore(path,1500,30);if err!=nil{t.Fatal(err)}
	if _,ok:=st.S.DailyCourtesy["cliente|2026-12-17"];!ok{t.Fatalf("legacy courtesy record missing: %#v",st.S.DailyCourtesy)}
	reloaded,err:=OpenStore(path,1500,30);if err!=nil{t.Fatal(err)}
	if _,ok:=reloaded.S.DailyCourtesy["cliente|2026-12-17"];!ok{t.Fatal("courtesy migration was not persisted")}
}


func TestAdminCanBlockAndUnblockIndividualDevice(t *testing.T) {
	st,err:=OpenStore(filepath.Join(t.TempDir(),"state.json"),1500,30);if err!=nil{t.Fatal(err)}
	st.S.Accounts["cliente"]=&Account{Username:"cliente",DeviceLimit:1,Devices:[]Device{{MAC:"AA:BB:CC:00:00:01",Status:"approved"}}}
	a:=&App{st:st,rt:NewMockRouter()}
	call:=func(blocked bool) int {
		body:=`{"username":"cliente","mac":"AA:BB:CC:00:00:01","blocked":`+strconv.FormatBool(blocked)+`}`
		req:=httptest.NewRequest("POST","/admin/api/device/block",strings.NewReader(body))
		req.Header.Set("X-Requested-With","fetch")
		rec:=httptest.NewRecorder()
		a.adminDeviceBlock(rec,req)
		return rec.Code
	}
	if code:=call(true);code!=200{t.Fatalf("block status=%d",code)}
	if st.S.Accounts["cliente"].Devices[0].Status!="blocked"{t.Fatal("device was not blocked")}
	if code:=call(false);code!=200{t.Fatalf("unblock status=%d",code)}
	if st.S.Accounts["cliente"].Devices[0].Status!="approved"{t.Fatal("device was not unblocked")}
}


func TestOnlyPendingPaymentsExpireFromAdminListAfterSixtyMinutes(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.FixedZone("BRT", -3*60*60))
	tests := []struct {
		name string
		created time.Time
		want bool
	}{
		{"within window", now.Add(-59*time.Minute), true},
		{"exactly sixty minutes", now.Add(-time.Hour), true},
		{"older than sixty minutes", now.Add(-time.Hour-time.Second), false},
		{"future timestamp", now.Add(time.Minute), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Payment{Created: tt.created, Status: "pending"}
			if got := paymentVisibleInAdmin(p, now); got != tt.want {
				t.Fatalf("paymentVisibleInAdmin()=%v, want %v", got, tt.want)
			}
		})
	}
}

func TestConnectedStatusShowsPaidDespiteNewPendingPix(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.FixedZone("BRT", -3*60*60))
	account := &Account{Expiry: now.Add(10*24*time.Hour)}
	approved := &Payment{Status: "approved", Paid: now.Add(-time.Hour)}
	pending := &Payment{Status: "pending", Created: now.Add(-time.Minute)}
	if got := connectedPaymentStatus(account, approved, pending, now); got != "Acesso ativo · Pix pago" {
		t.Fatalf("status=%q, want paid access", got)
	}
}

func TestConnectedStatusDoesNotKeepOldPendingPix(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.FixedZone("BRT", -3*60*60))
	account := &Account{Expiry: now.Add(-time.Minute)}
	pending := &Payment{Status: "pending", Created: now.Add(-time.Hour-time.Second)}
	if got := connectedPaymentStatus(account, nil, pending, now); got != "Vencido" {
		t.Fatalf("status=%q, want expired when pending Pix is older than one hour", got)
	}
}


func TestApprovedAndReviewPaymentsRemainVisibleAfterSixtyMinutes(t *testing.T) {
	now := time.Date(2026, 12, 17, 20, 0, 0, 0, time.FixedZone("BRT", -3*60*60))
	for _, status := range []string{"approved", "failed", "review"} {
		p := &Payment{Created: now.Add(-48*time.Hour), Status: status}
		if !paymentVisibleInAdmin(p, now) {
			t.Fatalf("%s payment should remain visible", status)
		}
	}
}

type activeSessionRouter struct {
	*MockRouter
	active []ActiveDevice
}
func (r *activeSessionRouter) ListActiveDevices() ([]ActiveDevice, error) {
	return r.active, nil
}


func TestRenameDeviceWithThreeDevicesChangesOnlyMACAndIDMatch(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["cliente"] = &Account{Username:"cliente", Devices:[]Device{
		{ID:"celular-id", MAC:"AA:BB:CC:00:00:01", Name:"Celular", Status:"approved"},
		{ID:"notebook-id", MAC:"AA:BB:CC:00:00:02", Name:"Notebook", Status:"approved"},
		{ID:"tablet-id", MAC:"AA:BB:CC:00:00:03", Name:"Tablet", Status:"approved"},
	}}
	a := &App{st:st, rt:NewMockRouter()}
	if err := a.renameDevice("cliente", "aa:bb:cc:00:00:02", "notebook-id", "Notebook de trabalho"); err != nil { t.Fatal(err) }
	got := st.S.Accounts["cliente"].Devices
	want := []string{"Celular", "Notebook de trabalho", "Tablet"}
	for i := range want { if got[i].Name != want[i] { t.Fatalf("device %d name=%q, want %q; devices=%#v", i, got[i].Name, want[i], got) } }
}

func TestRenameDeviceRejectsMismatchedIdentityWithoutChangingAnotherDevice(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["cliente"] = &Account{Username:"cliente", Devices:[]Device{
		{ID:"one", MAC:"AA:BB:CC:00:00:01", Name:"Celular"},
		{ID:"two", MAC:"AA:BB:CC:00:00:02", Name:"Notebook"},
	}}
	a := &App{st:st, rt:NewMockRouter()}
	if err := a.renameDevice("cliente", "AA:BB:CC:00:00:02", "one", "Nome indevido"); !errors.Is(err, errDeviceIdentityMismatch) { t.Fatalf("error=%v, want identity mismatch", err) }
	got := st.S.Accounts["cliente"].Devices
	if got[0].Name != "Celular" || got[1].Name != "Notebook" { t.Fatalf("a mismatched request changed a device: %#v", got) }
}

func TestRenameDeviceUsesIDToDisambiguateLegacyDuplicateMAC(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["cliente"] = &Account{Username:"cliente", Devices:[]Device{
		{ID:"legacy-one", MAC:"AA:BB:CC:00:00:01", Name:"Registro antigo"},
		{ID:"legacy-two", MAC:"aa:bb:cc:00:00:01", Name:"Registro correto"},
	}}
	a := &App{st:st, rt:NewMockRouter()}
	if err := a.renameDevice("cliente", "AA:BB:CC:00:00:01", "legacy-two", "Aparelho renomeado"); err != nil { t.Fatal(err) }
	got := st.S.Accounts["cliente"].Devices
	if got[0].Name != "Registro antigo" || got[1].Name != "Aparelho renomeado" { t.Fatalf("wrong duplicate MAC record changed: %#v", got) }
	if err := a.renameDevice("cliente", "AA:BB:CC:00:00:01", "", "Sem identidade"); !errors.Is(err, errDeviceIdentityMismatch) { t.Fatalf("ambiguous rename error=%v, want identity mismatch", err) }
}

func TestAddDeviceDoesNotOverwriteCustomNameOnReconnect(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["cliente"] = &Account{Username:"cliente", Devices:[]Device{{ID:"phone-id", MAC:"AA:BB:CC:00:00:01", Name:"Meu celular"}}}
	a := &App{st:st, rt:NewMockRouter()}
	if err := a.addDevice("cliente", "aa:bb:cc:00:00:01", "phone-id", "Nome automático"); err != nil { t.Fatal(err) }
	if got := st.S.Accounts["cliente"].Devices[0].Name; got != "Meu celular" { t.Fatalf("reconnect overwrote custom name: %q", got) }
}


func TestModeratorRoleDoesNotGrantFreeInternet(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	now := time.Now()
	st.S.Accounts["moderador"] = &Account{Username:"moderador", Role:"moderator", Expiry:now.Add(-time.Hour), Devices:[]Device{{MAC:"AA:BB:CC:00:00:11", Status:"approved"}}}
	router := NewMockRouter()
	a := &App{st:st, rt:router}
	a.reconcile()
	bindings, err := router.ListBindings()
	if err != nil { t.Fatal(err) }
	if len(bindings) != 0 { t.Fatalf("expired moderator received free internet: %#v", bindings) }
	st.mu.Lock()
	st.S.Accounts["moderador"].Expiry = now.Add(24*time.Hour)
	st.mu.Unlock()
	a.reconcile()
	bindings, err = router.ListBindings()
	if err != nil { t.Fatal(err) }
	if len(bindings) != 1 || bindings[0].MAC != "AA:BB:CC:00:00:11" { t.Fatalf("current moderator should receive internet: %#v", bindings) }
}

func TestSuperAdminIdentityDoesNotDependOnConfiguredUsername(t *testing.T) {
	_, cidr, err := net.ParseCIDR("192.168.88.0/24")
	if err != nil { t.Fatal(err) }
	a := &App{cfg:&Config{AdminNets:[]*net.IPNet{cidr}}, sessions:map[string]*session{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "192.168.88.10:1234"
	a.newSession(rec, req, "ernesto_a", superAdminSessionUser, true, time.Hour)
	cookies := rec.Result().Cookies()
	if len(cookies)==0 { t.Fatal("admin session cookie was not created") }
	req.AddCookie(cookies[0])
	if !a.isSuperAdmin(req) { t.Fatal("principal administrator was not recognized") }
	token := cookies[0].Value
	a.smu.Lock()
	a.sessions[token] = &session{user:"moderador", admin:true, exp:time.Now().Add(time.Hour)}
	a.smu.Unlock()
	if a.isSuperAdmin(req) { t.Fatal("moderator was incorrectly recognized as principal administrator") }
}



func TestDeviceStatusRefreshCachesRouterSnapshotAndKeepsLastGoodDataOnError(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	router := &activeSessionRouter{MockRouter: NewMockRouter(), active: []ActiveDevice{{MAC:"AA:BB:CC:00:00:01", Connected:true}}}
	a := &App{st:st, rt:router}
	a.refreshDeviceStatus()
	got, statusErr, checkedAt := a.deviceStatusSnapshot()
	if statusErr != "" || len(got) != 1 || got[0].MAC != "AA:BB:CC:00:00:01" || checkedAt.IsZero() {
		t.Fatalf("unexpected first snapshot: devices=%#v err=%q checked=%v", got, statusErr, checkedAt)
	}
	failing := &failingActiveRouter{activeSessionRouter: router}
	a.rt = failing
	a.refreshDeviceStatus()
	got, statusErr, checkedAt2 := a.deviceStatusSnapshot()
	if len(got) != 1 || got[0].MAC != "AA:BB:CC:00:00:01" || statusErr == "" || checkedAt2.Before(checkedAt) {
		t.Fatalf("last good snapshot was not preserved: devices=%#v err=%q checked=%v", got, statusErr, checkedAt2)
	}
}

type failingActiveRouter struct { *activeSessionRouter }
func (r *failingActiveRouter) ListActiveDevices() ([]ActiveDevice, error) { return nil, errors.New("router offline") }



func TestModeratorCannotManageOtherModeratorAccounts(t *testing.T) {
	_, adminNet, err := net.ParseCIDR("192.168.88.0/24")
	if err != nil { t.Fatal(err) }
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["moderador"] = &Account{Username: "moderador", Role: "moderator"}
	st.S.Accounts["cliente"] = &Account{Username: "cliente"}
	a := &App{
		st: st,
		cfg: &Config{AdminNets: []*net.IPNet{adminNet}},
		sessions: map[string]*session{
			"moderator-token": {user: "moderador", admin: true, exp: time.Now().Add(time.Hour)},
			"super-token": {user: superAdminSessionUser, admin: true, exp: time.Now().Add(time.Hour)},
		},
	}
	moderatorReq := httptest.NewRequest("POST", "/admin/api/block", strings.NewReader("{}"))
	moderatorReq.RemoteAddr = "192.168.88.10:12345"
	moderatorReq.AddCookie(&http.Cookie{Name: "ernesto_a", Value: "moderator-token"})
	if a.canManageTargetAccount(moderatorReq, "moderador") {
		t.Fatal("moderator must not manage a moderator account")
	}
	if !a.canManageTargetAccount(moderatorReq, "cliente") {
		t.Fatal("moderator should still manage a customer account")
	}
	superReq := httptest.NewRequest("POST", "/admin/api/block", strings.NewReader("{}"))
	superReq.RemoteAddr = "192.168.88.10:12345"
	superReq.AddCookie(&http.Cookie{Name: "ernesto_a", Value: "super-token"})
	if !a.canManageTargetAccount(superReq, "moderador") {
		t.Fatal("super administrator must manage moderator accounts")
	}
}

func TestModeratorAccountMutationReturnsForbidden(t *testing.T) {
	_, adminNet, err := net.ParseCIDR("192.168.88.0/24")
	if err != nil { t.Fatal(err) }
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	st.S.Accounts["alvo"] = &Account{Username: "alvo", Role: "moderator"}
	a := &App{
		st: st,
		cfg: &Config{AdminNets: []*net.IPNet{adminNet}},
		sessions: map[string]*session{
			"moderator-token": {user: "moderador", admin: true, exp: time.Now().Add(time.Hour)},
		},
	}
	body := `{"username":"alvo","blocked":true}`
	req := httptest.NewRequest("POST", "/admin/api/block", strings.NewReader(body))
	req.Header.Set("X-Requested-With", "fetch")
	req.RemoteAddr = "192.168.88.10:12345"
	req.AddCookie(&http.Cookie{Name: "ernesto_a", Value: "moderator-token"})
	rec := httptest.NewRecorder()
	a.adminBlock(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", rec.Code, rec.Body.String())
	}
	if st.S.Accounts["alvo"].Blocked {
		t.Fatal("forbidden mutation changed target account")
	}
}


func TestDeleteAccountRemovesPlanPaymentsCourtesyAndSessions(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	now := time.Now()
	st.S.Accounts["cliente"] = &Account{Username:"cliente", Expiry:now.Add(30*24*time.Hour), Devices:[]Device{{MAC:"AA:BB:CC:00:00:01", Status:"approved"}}}
	st.S.Payments["pay-1"] = &Payment{Ref:"pay-1", Username:"cliente", Status:"pending"}
	st.S.Payments["pay-2"] = &Payment{Ref:"pay-2", Username:"outro", Status:"approved"}
	st.S.Windows["AA:BB:CC:00:00:01"] = now.Add(10*time.Minute)
	st.S.LastWindow["AA:BB:CC:00:00:01"] = now
	st.S.DailyCourtesy["cliente|2026-12-17"] = CourtesyRecord{Username:"cliente", Date:"2026-12-17"}
	a := &App{st:st, rt:NewMockRouter(), sessions:map[string]*session{"user-token":{user:"cliente",admin:false,exp:now.Add(time.Hour)}}}
	if err := a.deleteAccount("cliente"); err != nil { t.Fatal(err) }
	if st.S.Accounts["cliente"] != nil { t.Fatal("account still exists") }
	if st.S.Payments["pay-1"] != nil || st.S.Payments["pay-2"] == nil { t.Fatal("account payments were not selectively removed") }
	if _, ok := st.S.Windows["AA:BB:CC:00:00:01"]; ok { t.Fatal("courtesy window remains") }
	if _, ok := st.S.LastWindow["AA:BB:CC:00:00:01"]; ok { t.Fatal("last courtesy timestamp remains") }
	if len(st.S.DailyCourtesy) != 0 { t.Fatal("daily courtesy history remains") }
	if _, ok := a.sessions["user-token"]; ok { t.Fatal("account session remains valid") }
}

func TestDeleteAccountRejectsMissingAccount(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "state.json"), 1500, 30)
	if err != nil { t.Fatal(err) }
	a := &App{st:st, rt:NewMockRouter(), sessions:map[string]*session{}}
	if err := a.deleteAccount("inexistente"); err == nil { t.Fatal("expected missing account error") }
}
