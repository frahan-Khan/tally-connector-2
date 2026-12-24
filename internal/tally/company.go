package tally

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
)

// Company is how TallyPrime identifies an open company. TallyPrime selects the import company by name only, so the
// GUID (or number + data folder) is what proves it is the right books.
type Company struct {
	Name       string `json:"name"`
	GUID       string `json:"guid,omitempty"`
	Number     string `json:"number,omitempty"`
	DataPath   string `json:"dataPath,omitempty"`
	BooksFrom  string `json:"booksFrom,omitempty"`
	PeriodFrom string `json:"periodFrom,omitempty"`
	PeriodTo   string `json:"periodTo,omitempty"`
}

// CompaniesRequest is the read-only export used to list open companies.
const CompaniesRequest = `<ENVELOPE><HEADER><VERSION>1</VERSION><TALLYREQUEST>Export</TALLYREQUEST><TYPE>Collection</TYPE><ID>XLTCompanies</ID></HEADER>` +
	`<BODY><DESC><STATICVARIABLES><SVEXPORTFORMAT>$$SysName:XML</SVEXPORTFORMAT></STATICVARIABLES><TDL><TDLMESSAGE>` +
	`<COLLECTION NAME="XLTCompanies" ISMODIFY="No"><TYPE>Company</TYPE><NATIVEMETHOD>Name</NATIVEMETHOD><NATIVEMETHOD>GUID</NATIVEMETHOD>` +
	`<NATIVEMETHOD>CompanyNumber</NATIVEMETHOD><NATIVEMETHOD>Destination</NATIVEMETHOD><NATIVEMETHOD>BooksFrom</NATIVEMETHOD>` +
	`<NATIVEMETHOD>StartingFrom</NATIVEMETHOD><NATIVEMETHOD>EndingAt</NATIVEMETHOD></COLLECTION></TDLMESSAGE></TDL></DESC></BODY></ENVELOPE>`

var (
	companyRe   = regexp.MustCompile(`(?s)<COMPANY\b[^>]*?\bNAME="([^"]*)"[^>]*?(?:/>|>(.*?)</COMPANY>)`)
	lineErrorRe = regexp.MustCompile(`(?s)<LINEERROR>(.*?)</LINEERROR>`)
)

// Companies lists the companies open in the TallyPrime on port.
func (c *Client) Companies(ctx context.Context, port int, timeout time.Duration) ([]Company, error) {
	body, err := c.Post(ctx, port, CompaniesRequest, timeout)
	if err != nil {
		return nil, err
	}
	if m := lineErrorRe.FindStringSubmatch(body); m != nil {
		return nil, &Error{Msg: "TallyPrime: " + html.UnescapeString(strings.TrimSpace(m[1])), Sent: true}
	}
	return ParseCompanies(body), nil
}

func ParseCompanies(body string) []Company {
	var out []Company
	for _, m := range companyRe.FindAllStringSubmatch(body, -1) {
		name := strings.TrimSpace(html.UnescapeString(m[1]))
		if name == "" {
			continue
		}
		in := m[2]
		out = append(out, Company{Name: name, GUID: child(in, "GUID"), Number: child(in, "COMPANYNUMBER"), DataPath: child(in, "DESTINATION"),
			BooksFrom: child(in, "BOOKSFROM"), PeriodFrom: child(in, "STARTINGFROM"), PeriodTo: child(in, "ENDINGAT")})
	}
	return out
}

func child(inner, tag string) string {
	re := regexp.MustCompile(`(?s)<` + tag + `\b[^>]*>(.*?)</` + tag + `>`)
	m := re.FindStringSubmatch(inner)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(m[1]))
}

// Same reports whether open company c is the expected one: by GUID when known, else number + data folder. Never by name.
func Same(c, expect Company) bool {
	if expect.GUID != "" {
		return strings.EqualFold(c.GUID, expect.GUID)
	}
	if expect.Number != "" && expect.DataPath != "" {
		return c.Number == expect.Number && strings.EqualFold(c.DataPath, expect.DataPath)
	}
	return false
}

// Locate confirms that exactly the expected company is open on this TallyPrime and alone under its name.
func Locate(open []Company, expect Company) (Company, error) {
	var match []Company
	for _, c := range open {
		if Same(c, expect) {
			match = append(match, c)
		}
	}
	if len(match) == 0 {
		return Company{}, fmt.Errorf("the selected company '%s' is not open in this TallyPrime", expect.Name)
	}
	if len(match) > 1 {
		return Company{}, fmt.Errorf("more than one open company matches '%s'", expect.Name)
	}
	m := match[0]
	if m.Name != expect.Name {
		return Company{}, fmt.Errorf("the selected company is now named '%s' (expected '%s')", m.Name, expect.Name)
	}
	n := 0
	for _, c := range open {
		if strings.EqualFold(strings.TrimSpace(c.Name), strings.TrimSpace(m.Name)) {
			n++
		}
	}
	if n > 1 {
		return Company{}, fmt.Errorf("two companies named '%s' are open; TallyPrime selects by name, so the destination is ambiguous", m.Name)
	}
	return m, nil
}
