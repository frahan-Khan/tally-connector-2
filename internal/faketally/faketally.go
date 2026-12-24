// Package faketally is a stand-in TallyPrime XML server for tests and isolated end-to-end runs. It never touches
// real TallyPrime data.
package faketally

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"tallyconnector2/internal/tally"
)

type Server struct {
	mu        sync.Mutex
	Companies []tally.Company
	Imports   map[string][]string // by company name
	// Masters by company (lower case) -> element (LEDGER, GROUP, UNIT...) -> lower-case name -> exact name, parent/unit
	Masters map[string]map[string]map[string][2]string
	Created []string // "company|ELEMENT|name" in order
	ln        net.Listener
	srv       *http.Server
}

var companyVar = regexp.MustCompile(`(?s)<SVCURRENTCOMPANY>(.*?)</SVCURRENTCOMPANY>`)

// Start listens on 127.0.0.1:port (0 = any free port).
func Start(port int, companies ...tally.Company) (*Server, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	s := &Server{Companies: companies, Imports: map[string][]string{}, Masters: map[string]map[string]map[string][2]string{}, ln: ln}
	s.srv = &http.Server{Handler: http.HandlerFunc(s.serve)}
	go s.srv.Serve(ln)
	return s, nil
}

func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *Server) Close() { s.srv.Close() }

func (s *Server) ImportCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.Imports {
		n += len(v)
	}
	return n
}

func esc(v string) string { return strings.ReplaceAll(v, "&", "&amp;") }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	body := string(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	target := ""
	if m := companyVar.FindStringSubmatch(body); m != nil {
		target = strings.ReplaceAll(m[1], "&amp;", "&")
		found := false
		for _, c := range s.Companies {
			if strings.EqualFold(c.Name, target) {
				found = true
			}
		}
		if !found {
			fmt.Fprintf(w, "<RESPONSE><LINEERROR>Could not set &apos;SVCurrentCompany&apos; to &apos;%s&apos;</LINEERROR></RESPONSE>", esc(target))
			return
		}
	} else if len(s.Companies) > 0 {
		target = s.Companies[0].Name
	}
	if strings.Contains(body, "<TALLYREQUEST>Export</TALLYREQUEST>") {
		switch {
		case strings.Contains(body, "<TYPE>Company</TYPE>"):
			var sb strings.Builder
			sb.WriteString("<ENVELOPE><BODY><DATA><COLLECTION>")
			for _, c := range s.Companies {
				fmt.Fprintf(&sb, `<COMPANY NAME="%s" RESERVEDNAME=""><NAME>%s</NAME><GUID TYPE="String">%s</GUID><COMPANYNUMBER TYPE="Number"> %s</COMPANYNUMBER><DESTINATION TYPE="String">%s</DESTINATION><STARTINGFROM TYPE="Date">20260401</STARTINGFROM></COMPANY>`,
					esc(c.Name), esc(c.Name), c.GUID, c.Number, esc(c.DataPath))
			}
			sb.WriteString("</COLLECTION></DATA></BODY></ENVELOPE>")
			io.WriteString(w, sb.String())
		default:
			coll := body[max(0, strings.Index(body, "<COLLECTION ")):]
			m := typeRe.FindStringSubmatch(coll)
			el := ""
			if m != nil {
				el = elements[m[1]]
			}
			var sb strings.Builder
			sb.WriteString("<ENVELOPE>")
			if el != "" && target != "" {
				for _, v := range s.mastersOf(target)[el] {
					fmt.Fprintf(&sb, `<%s NAME="%s">`, el, esc(v[0]))
					if v[1] != "" {
						tag := "PARENT"
						if el == "STOCKITEM" {
							tag = "BASEUNITS"
						}
						fmt.Fprintf(&sb, "<%s>%s</%s>", tag, esc(v[1]), tag)
					}
					fmt.Fprintf(&sb, "</%s>", el)
				}
			}
			sb.WriteString("</ENVELOPE>")
			io.WriteString(w, sb.String())
		}
		return
	}
	if strings.Contains(body, "<REPORTNAME>All Masters</REPORTNAME>") {
		n := 0
		for _, m := range masterRe.FindAllStringSubmatch(body, -1) {
			el, name := m[1], strings.ReplaceAll(m[2], "&amp;", "&")
			parent := child(m[3], "PARENT")
			if el == "STOCKITEM" {
				parent = child(m[3], "BASEUNITS")
			}
			ms := s.mastersOf(target)
			if _, ok := ms[el][strings.ToLower(name)]; ok {
				fmt.Fprintf(w, "<RESPONSE><LINEERROR>'%s' already exists</LINEERROR><CREATED>0</CREATED><ERRORS>1</ERRORS><EXCEPTIONS>0</EXCEPTIONS></RESPONSE>", esc(name))
				return
			}
			if ms[el] == nil {
				ms[el] = map[string][2]string{}
			}
			ms[el][strings.ToLower(name)] = [2]string{name, parent}
			s.Created = append(s.Created, target+"|"+el+"|"+name)
			n++
		}
		fmt.Fprintf(w, "<RESPONSE><CREATED>%d</CREATED><ALTERED>0</ALTERED><ERRORS>0</ERRORS><EXCEPTIONS>0</EXCEPTIONS></RESPONSE>", n)
		return
	}
	s.Imports[target] = append(s.Imports[target], body)
	fmt.Fprintf(w, "<RESPONSE><CREATED>1</CREATED><ALTERED>0</ALTERED><DELETED>0</DELETED><LASTVCHID>%d</LASTVCHID><ERRORS>0</ERRORS><EXCEPTIONS>0</EXCEPTIONS></RESPONSE>", len(s.Imports[target]))
}

var (
	typeRe   = regexp.MustCompile(`<TYPE>(\w+)</TYPE>`)
	masterRe = regexp.MustCompile(`(?s)<(LEDGER|GROUP|STOCKITEM|STOCKGROUP|STOCKCATEGORY|GODOWN|UNIT) NAME="([^"]*)"[^>]*>(.*?)</(?:LEDGER|GROUP|STOCKITEM|STOCKGROUP|STOCKCATEGORY|GODOWN|UNIT)>`)
	elements = map[string]string{"Ledger": "LEDGER", "Group": "GROUP", "StockItem": "STOCKITEM", "StockGroup": "STOCKGROUP",
		"StockCategory": "STOCKCATEGORY", "Godown": "GODOWN", "Unit": "UNIT", "VoucherType": "VOUCHERTYPE"}
)

func child(inner, tag string) string {
	m := regexp.MustCompile(`(?s)<` + tag + `>(.*?)</` + tag + `>`).FindStringSubmatch(inner)
	if m == nil {
		return ""
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

// mastersOf returns a company's masters, seeded with typical defaults (caller holds s.mu).
func (s *Server) mastersOf(company string) map[string]map[string][2]string {
	k := strings.ToLower(company)
	if m, ok := s.Masters[k]; ok {
		return m
	}
	m := map[string]map[string][2]string{}
	add := func(el, name, extra string) {
		if m[el] == nil {
			m[el] = map[string][2]string{}
		}
		m[el][strings.ToLower(name)] = [2]string{name, extra}
	}
	for _, g := range []string{"Sundry Debtors", "Sundry Creditors", "Sales Accounts", "Purchase Accounts", "Bank Accounts", "Cash-in-Hand", "Duties & Taxes", "Indirect Expenses"} {
		add("GROUP", g, "Primary")
	}
	add("LEDGER", "ABC Traders", "Sundry Debtors")
	add("LEDGER", "HDFC Bank", "Bank Accounts")
	add("LEDGER", "Cash", "Cash-in-Hand")
	add("LEDGER", "Sales", "Sales Accounts")
	for _, v := range []string{"Receipt", "Payment", "Sales", "Purchase", "Journal", "Contra"} {
		add("VOUCHERTYPE", v, v)
	}
	add("UNIT", "Nos", "")
	add("GODOWN", "Main Location", "")
	s.Masters[k] = m
	return m
}
