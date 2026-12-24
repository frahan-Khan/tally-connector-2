package link

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"tallyconnector2/internal/discovery"
	"tallyconnector2/internal/journal"
	"tallyconnector2/internal/tally"
)

// Request is a message from the server: "tally" (read or import) or "result" (journaled outcome of an import).
type Request struct {
	Type           string         `json:"type"`
	RequestID      string         `json:"requestId"`
	Port           int            `json:"port"`
	Purpose        string         `json:"purpose"`
	XML            string         `json:"xml"`
	TimeoutSeconds int            `json:"timeoutSeconds"`
	Expect         *tally.Company `json:"expect"`
	Ref            string         `json:"ref"`
}

type Response struct {
	Type         string `json:"type"`
	RequestID    string `json:"requestId"`
	OK           bool   `json:"ok"`
	Body         string `json:"body,omitempty"`
	Error        string `json:"error,omitempty"`
	Sent         bool   `json:"sent"`
	State        string `json:"state,omitempty"`
	JournalSince string `json:"journalSince,omitempty"`
}

func fail(req Request, sent bool, format string, args ...any) Response {
	return Response{Type: "response", RequestID: req.RequestID, Error: fmt.Sprintf(format, args...), Sent: sent}
}

func (a *Agent) Handle(ctx context.Context, req Request) Response {
	switch {
	case req.Type == "result":
		return a.result(req)
	case req.Type == "tally" && req.Purpose == "read":
		return a.read(ctx, req)
	case req.Type == "tally" && req.Purpose == "import":
		return a.importVoucher(ctx, req, tally.CheckImport)
	case req.Type == "tally" && req.Purpose == "master":
		return a.importVoucher(ctx, req, tally.CheckMaster)
	}
	return fail(req, false, "unsupported request")
}

func (a *Agent) timeout(req Request) time.Duration {
	t := time.Duration(req.TimeoutSeconds) * time.Second
	if t <= 0 {
		t = 60 * time.Second
	}
	return t
}

func (a *Agent) read(ctx context.Context, req Request) Response {
	if err := tally.CheckRead(req.XML); err != nil {
		a.Log.Warn("refused a read request", "requestId", req.RequestID, "reason", err)
		return fail(req, false, "Refused by the Local Tally Agent: %v", err)
	}
	if err := a.unambiguous(req.Port); err != nil {
		return fail(req, false, "%v", err)
	}
	body, err := a.Tally.Post(ctx, req.Port, req.XML, a.timeout(req))
	if err != nil {
		return fail(req, sentOf(err), "%v", err)
	}
	return Response{Type: "response", RequestID: req.RequestID, OK: true, Body: body}
}

// importVoucher posts a guarded write (vouchers or new masters) after re-verifying the company, at most once per request id.
func (a *Agent) importVoucher(ctx context.Context, req Request, check func(xml, company string) error) Response {
	if req.Expect == nil || req.Expect.Name == "" || (req.Expect.GUID == "" && (req.Expect.Number == "" || req.Expect.DataPath == "")) {
		return fail(req, false, "Refused by the Local Tally Agent: the import does not identify its destination company")
	}
	if err := check(req.XML, req.Expect.Name); err != nil {
		a.Log.Warn("refused an import request", "requestId", req.RequestID, "reason", err)
		return fail(req, false, "Refused by the Local Tally Agent: %v", err)
	}
	// imports into one TallyPrime go one at a time, each checked just before it is posted
	l := a.lock(req.Port)
	l.Lock()
	defer l.Unlock()

	if e, ok := a.Journal.Get(req.RequestID); ok {
		return a.replay(req, e)
	}
	if err := a.unambiguous(req.Port); err != nil {
		return fail(req, false, "%v", err)
	}
	open, err := a.Tally.Companies(ctx, req.Port, 15*time.Second)
	if err != nil {
		return fail(req, false, "Could not re-check the destination company before importing: %v", err)
	}
	if _, err := tally.Locate(open, *req.Expect); err != nil {
		a.Log.Warn("destination check failed; import not sent", "requestId", req.RequestID, "port", req.Port, "reason", err)
		return fail(req, false, "Not sent: %v on port %d of this PC.", err, req.Port)
	}
	e, fresh, err := a.Journal.Begin(req.RequestID, req.Port, req.Expect.GUID)
	if err != nil {
		return fail(req, false, "Not sent: the agent could not write its journal: %v", err)
	}
	if !fresh {
		return a.replay(req, e)
	}
	body, err := a.Tally.Post(ctx, req.Port, req.XML, a.timeout(req))
	if err != nil {
		if !sentOf(err) {
			_ = a.Journal.Abort(req.RequestID)
			return fail(req, false, "%v", err)
		}
		a.Log.Warn("import outcome unknown", "requestId", req.RequestID, "err", err)
		return fail(req, true, "%v", err)
	}
	if err := a.Journal.Finish(req.RequestID, body); err != nil {
		a.Log.Error("could not journal TallyPrime's answer", "requestId", req.RequestID, "err", err)
	}
	a.Log.Info("posted to TallyPrime", "purpose", req.Purpose, "requestId", req.RequestID, "port", req.Port, "company", req.Expect.Name)
	return Response{Type: "response", RequestID: req.RequestID, OK: true, Body: body, Sent: true}
}

// replay answers a repeated request id from the journal and never posts it again.
func (a *Agent) replay(req Request, e journal.Entry) Response {
	switch e.State {
	case journal.Done:
		return Response{Type: "response", RequestID: req.RequestID, OK: true, Body: e.Body, Sent: true}
	case journal.NotSent:
		return fail(req, false, "This request id was already used and did not reach TallyPrime; the server must use a new id.")
	default:
		return fail(req, true, "An earlier attempt with this request id may have reached TallyPrime and its outcome is unknown; it is not sent again.")
	}
}

func (a *Agent) result(req Request) Response {
	r := Response{Type: "response", RequestID: req.RequestID, OK: true, JournalSince: a.Journal.Since.Format(time.RFC3339Nano)}
	e, ok := a.Journal.Get(req.Ref)
	switch {
	case !ok || e.State == journal.NotSent:
		r.State = "not-found"
	case e.State == journal.Done:
		r.State, r.Body = "done", e.Body
	default:
		r.State = "unknown"
	}
	return r
}

func (a *Agent) unambiguous(port int) error {
	if !discovery.Supported {
		return nil
	}
	eps, err := discovery.Discover([]int{port}, false)
	if err != nil {
		return fmt.Errorf("could not check which program listens on port %d: %v", port, err)
	}
	for _, e := range eps {
		if e.Port == port && e.Ambiguous() {
			return fmt.Errorf("more than one process is listening on port %d of this PC, so the request could reach either; not sent", port)
		}
	}
	return nil
}

func (a *Agent) lock(port int) *sync.Mutex {
	a.portMu.Lock()
	defer a.portMu.Unlock()
	if a.portLock == nil {
		a.portLock = map[int]*sync.Mutex{}
	}
	l := a.portLock[port]
	if l == nil {
		l = &sync.Mutex{}
		a.portLock[port] = l
	}
	return l
}

func sentOf(err error) bool {
	var te *tally.Error
	if errors.As(err, &te) {
		return te.Sent
	}
	return true
}
