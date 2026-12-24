package link

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"tallyconnector2/internal/faketally"
	"tallyconnector2/internal/journal"
	"tallyconnector2/internal/tally"
)

var (
	compA = tally.Company{Name: "Company A", GUID: "guid-a", Number: "100001", DataPath: `C:\Fake\1`}
	compB = tally.Company{Name: "Company B", GUID: "guid-b", Number: "100002", DataPath: `C:\Fake\2`}
)

func importXML(company string) string {
	return `<ENVELOPE><HEADER><TALLYREQUEST>Import Data</TALLYREQUEST></HEADER><BODY><IMPORTDATA><REQUESTDESC><REPORTNAME>Vouchers</REPORTNAME><STATICVARIABLES>` +
		`<SVCURRENTCOMPANY>` + company + `</SVCURRENTCOMPANY></STATICVARIABLES></REQUESTDESC><REQUESTDATA><TALLYMESSAGE xmlns:UDF="TallyUDF">` +
		`<VOUCHER REMOTEID="XLT-1" VCHTYPE="Receipt" ACTION="Create"><DATE>20260401</DATE></VOUCHER></TALLYMESSAGE></REQUESTDATA></IMPORTDATA></BODY></ENVELOPE>`
}

func newAgent(t *testing.T, url string, ports ...int) *Agent {
	j, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return &Agent{URL: url, AgentID: "agent-1", Secret: "s3cret", Version: "test", Ports: ports, Discover: false,
		Tally: tally.NewClient(), Journal: j, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

type server struct {
	conns   chan *websocket.Conn
	accepts atomic.Int32
}

func startServer(t *testing.T) (*server, string) {
	s := &server{conns: make(chan *websocket.Conn, 4)}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer agent-1.s3cret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(32 << 20)
		s.accepts.Add(1)
		s.conns <- c
		<-r.Context().Done()
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return s, "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent-ws"
}

func send(t *testing.T, c *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, c *websocket.Conn, typ string) map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		var m map[string]any
		json.Unmarshal(b, &m)
		if m["type"] == typ {
			return m
		}
	}
}

func request(t *testing.T, c *websocket.Conn, req map[string]any) map[string]any {
	send(t, c, req)
	for {
		m := next(t, c, "response")
		if m["requestId"] == req["requestId"] {
			return m
		}
	}
}

func TestAgentProtocolEndToEnd(t *testing.T) {
	ft, err := faketally.Start(0, compA, compB)
	if err != nil {
		t.Fatal(err)
	}
	defer ft.Close()
	srv, url := startServer(t)
	a := newAgent(t, url, ft.Port())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)

	c := <-srv.conns
	send(t, c, map[string]any{"type": "welcome", "status": "APPROVED"})
	hello := next(t, c, "hello")
	if hello["agentVersion"] != "test" {
		t.Errorf("hello: %v", hello)
	}
	send(t, c, map[string]any{"type": "inventory-request"})
	inv := next(t, c, "inventory")["instances"].([]any)
	if len(inv) != 1 || len(inv[0].(map[string]any)["companies"].([]any)) != 2 {
		t.Fatalf("inventory: %v", inv)
	}

	imp := map[string]any{"type": "tally", "requestId": "XLT-1#1", "purpose": "import", "port": ft.Port(), "xml": importXML("Company B"),
		"timeoutSeconds": 10, "expect": compB}
	r := request(t, c, imp)
	if r["ok"] != true || !strings.Contains(r["body"].(string), "<CREATED>1</CREATED>") {
		t.Fatalf("import: %v", r)
	}
	if r2 := request(t, c, imp); r2["ok"] != true || r2["body"] != r["body"] {
		t.Fatalf("duplicate id must replay the journaled answer: %v", r2)
	}
	if ft.ImportCount() != 1 || len(ft.Imports["Company B"]) != 1 {
		t.Fatalf("TallyPrime must receive the voucher exactly once, got %d", ft.ImportCount())
	}

	// expected company not open (GUID differs) -> refused, never sent
	wrong := map[string]any{"type": "tally", "requestId": "XLT-2#1", "purpose": "import", "port": ft.Port(), "xml": importXML("Company B"),
		"timeoutSeconds": 10, "expect": tally.Company{Name: "Company B", GUID: "guid-other"}}
	if r := request(t, c, wrong); r["ok"] != false || r["sent"] != false {
		t.Fatalf("wrong company: %v", r)
	}
	// SVCURRENTCOMPANY differing from the verified company -> refused
	mismatch := map[string]any{"type": "tally", "requestId": "XLT-3#1", "purpose": "import", "port": ft.Port(), "xml": importXML("Company A"),
		"timeoutSeconds": 10, "expect": compB}
	if r := request(t, c, mismatch); r["ok"] != false {
		t.Fatalf("company mismatch: %v", r)
	}
	// an import disguised as a read -> refused
	if r := request(t, c, map[string]any{"type": "tally", "requestId": "rd-1", "purpose": "read", "port": ft.Port(), "xml": importXML("Company B")}); r["ok"] != false {
		t.Fatalf("import as read: %v", r)
	}
	if ft.ImportCount() != 1 {
		t.Fatalf("refused requests reached TallyPrime: %d", ft.ImportCount())
	}
	// journaled outcomes
	if r := request(t, c, map[string]any{"type": "result", "requestId": "q1", "ref": "XLT-1#1"}); r["state"] != "done" || r["body"] == "" || r["journalSince"] == "" {
		t.Fatalf("result done: %v", r)
	}
	if r := request(t, c, map[string]any{"type": "result", "requestId": "q2", "ref": "XLT-9#1"}); r["state"] != "not-found" {
		t.Fatalf("result unknown id: %v", r)
	}
	// master creation: guarded like imports, journaled, only into the verified company
	masterXML := strings.NewReplacer("<REPORTNAME>Vouchers</REPORTNAME>", "<REPORTNAME>All Masters</REPORTNAME>",
		`<VOUCHER REMOTEID="XLT-1" VCHTYPE="Receipt" ACTION="Create"><DATE>20260401</DATE></VOUCHER>`,
		`<LEDGER NAME="New Customer" ACTION="Create"><PARENT>Sundry Debtors</PARENT></LEDGER>`).Replace(importXML("Company B"))
	mreq := map[string]any{"type": "tally", "requestId": "XLM-1#1", "purpose": "master", "port": ft.Port(), "xml": masterXML, "timeoutSeconds": 10, "expect": compB}
	if r := request(t, c, mreq); r["ok"] != true || !strings.Contains(r["body"].(string), "<CREATED>1</CREATED>") {
		t.Fatalf("master: %v", r)
	}
	if r := request(t, c, mreq); r["ok"] != true || len(ft.Created) != 1 || ft.Created[0] != "Company B|LEDGER|New Customer" {
		t.Fatalf("master duplicate id must not create twice: %v %v", r, ft.Created)
	}
	alter := map[string]any{"type": "tally", "requestId": "XLM-2#1", "purpose": "master", "port": ft.Port(),
		"xml": strings.Replace(masterXML, `ACTION="Create"`, `ACTION="Alter"`, 1), "timeoutSeconds": 10, "expect": compB}
	if r := request(t, c, alter); r["ok"] != false || r["sent"] != false {
		t.Fatalf("alter must be refused: %v", r)
	}
	if r := request(t, c, map[string]any{"type": "tally", "requestId": "XLM-3#1", "purpose": "import", "port": ft.Port(), "xml": masterXML, "timeoutSeconds": 10, "expect": compB}); r["ok"] != false {
		t.Fatalf("masters disguised as voucher import: %v", r)
	}
	// TallyPrime down -> not sent
	ft.Close()
	down := map[string]any{"type": "tally", "requestId": "XLT-4#1", "purpose": "import", "port": ft.Port(), "xml": importXML("Company B"), "timeoutSeconds": 5, "expect": compB}
	if r := request(t, c, down); r["ok"] != false || r["sent"] != false {
		t.Fatalf("tally down: %v", r)
	}
	// ping/pong and reconnect after the server drops the link
	send(t, c, map[string]any{"type": "ping"})
	next(t, c, "pong")
	c.CloseNow()
	select {
	case c2 := <-srv.conns:
		send(t, c2, map[string]any{"type": "welcome", "status": "APPROVED"})
		next(t, c2, "hello")
	case <-time.After(15 * time.Second):
		t.Fatal("agent did not reconnect")
	}
}

func TestRejectedCredentialStopsAfterRepeatedRefusals(t *testing.T) {
	_, url := startServer(t)
	a := newAgent(t, url)
	a.Secret = "wrong"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.Run(ctx); err != Rejected {
		t.Fatalf("want Rejected, got %v", err)
	}
}
