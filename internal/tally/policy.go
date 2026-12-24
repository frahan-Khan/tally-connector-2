package tally

import (
	"errors"
	"html"
	"regexp"
	"strings"
)

// The agent only relays two kinds of request, whatever the cloud asks: read-only exports, and imports that create
// vouchers in one named company. Everything else (masters, deletes, alters, custom TDL code) is refused here, so a
// compromised or buggy server still cannot change or remove existing books through this PC.

var (
	tdlRe        = regexp.MustCompile(`(?s)<TDLMESSAGE>(.*?)</TDLMESSAGE>`)
	tagRe        = regexp.MustCompile(`<([A-Za-z][A-Za-z0-9_.:]*)\b`)
	actionRe     = regexp.MustCompile(`(?i)\bACTION\s*=\s*"([^"]*)"`)
	voucherRe    = regexp.MustCompile(`<VOUCHER\b`)
	companyVarRe = regexp.MustCompile(`(?s)<SVCURRENTCOMPANY>(.*?)</SVCURRENTCOMPANY>`)
	msgRe        = regexp.MustCompile(`(?s)<TALLYMESSAGE\b[^>]*>(.*)</TALLYMESSAGE>`)
	tokenRe      = regexp.MustCompile(`(?s)<(/?)([A-Za-z][A-Za-z0-9.:_]*)\b[^>]*?(/?)>`)
)

var tdlAllowed = map[string]bool{"COLLECTION": true, "TYPE": true, "NATIVEMETHOD": true, "FETCH": true, "CHILDOF": true, "BELONGSTO": true}

// CheckRead allows only an Export request whose inline TDL merely declares collections of fields.
func CheckRead(xml string) error {
	u := strings.ToUpper(xml)
	if !strings.Contains(u, "<TALLYREQUEST>EXPORT</TALLYREQUEST>") {
		return errors.New("only export (read) requests are allowed for reads")
	}
	if strings.Contains(u, "IMPORTDATA") || strings.Contains(u, "IMPORT DATA") || actionRe.MatchString(xml) {
		return errors.New("a read request must not import or change data")
	}
	for _, t := range tdlRe.FindAllStringSubmatch(xml, -1) {
		for _, m := range tagRe.FindAllStringSubmatch(t[1], -1) {
			if !tdlAllowed[strings.ToUpper(m[1])] {
				return errors.New("custom TDL element <" + m[1] + "> is not allowed")
			}
		}
	}
	return nil
}

// CheckImport allows only "Import Data" of vouchers with ACTION="Create" into exactly company, with no TDL.
func CheckImport(xml, company string) error {
	u := strings.ToUpper(xml)
	if !strings.Contains(u, "<TALLYREQUEST>IMPORT DATA</TALLYREQUEST>") || !strings.Contains(u, "<REPORTNAME>VOUCHERS</REPORTNAME>") {
		return errors.New("only voucher imports are allowed")
	}
	if strings.Contains(u, "<TDL") {
		return errors.New("an import must not carry TDL")
	}
	cs := companyVarRe.FindAllStringSubmatch(xml, -1)
	if len(cs) != 1 || html.UnescapeString(strings.TrimSpace(cs[0][1])) != company {
		return errors.New("the import must name exactly the verified destination company")
	}
	m := msgRe.FindStringSubmatch(xml)
	if m == nil {
		return errors.New("no TALLYMESSAGE in the import")
	}
	n := len(voucherRe.FindAllString(m[1], -1))
	if n == 0 {
		return errors.New("no voucher in the import")
	}
	acts := actionRe.FindAllStringSubmatch(xml, -1)
	if len(acts) != n {
		return errors.New("every voucher must say ACTION=\"Create\", and nothing else may carry an action")
	}
	for _, a := range acts {
		if !strings.EqualFold(a[1], "Create") {
			return errors.New("only ACTION=\"Create\" is allowed (found \"" + a[1] + "\")")
		}
	}
	// top-level objects in TALLYMESSAGE must all be vouchers (no ledgers, items, groups...)
	depth := 0
	for _, tok := range tokenRe.FindAllStringSubmatch(m[1], -1) {
		closing, name, self := tok[1] == "/", strings.ToUpper(tok[2]), tok[3] == "/"
		switch {
		case closing:
			depth--
		case depth == 0 && name != "VOUCHER":
			return errors.New("only vouchers may be imported (found <" + tok[2] + ">)")
		case !self:
			depth++
		}
	}
	return nil
}

var masterAllowed = map[string]bool{"LEDGER": true, "GROUP": true, "STOCKITEM": true, "STOCKGROUP": true, "STOCKCATEGORY": true, "GODOWN": true, "UNIT": true}

// CheckMaster allows only "Import Data" of new masters (ledger, group, stock item/group/category, godown, unit) with
// ACTION="Create" into exactly company, with no TDL. Existing masters can never be altered or deleted this way.
func CheckMaster(xml, company string) error {
	u := strings.ToUpper(xml)
	if !strings.Contains(u, "<TALLYREQUEST>IMPORT DATA</TALLYREQUEST>") || !strings.Contains(u, "<REPORTNAME>ALL MASTERS</REPORTNAME>") {
		return errors.New("only master creation requests are allowed")
	}
	if strings.Contains(u, "<TDL") {
		return errors.New("a master request must not carry TDL")
	}
	cs := companyVarRe.FindAllStringSubmatch(xml, -1)
	if len(cs) != 1 || html.UnescapeString(strings.TrimSpace(cs[0][1])) != company {
		return errors.New("the request must name exactly the verified destination company")
	}
	m := msgRe.FindStringSubmatch(xml)
	if m == nil {
		return errors.New("no TALLYMESSAGE in the request")
	}
	depth, top := 0, 0
	for _, tok := range tokenRe.FindAllStringSubmatch(m[1], -1) {
		closing, name, self := tok[1] == "/", strings.ToUpper(tok[2]), tok[3] == "/"
		switch {
		case closing:
			depth--
		case depth == 0:
			if !masterAllowed[name] {
				return errors.New("only ledgers, groups, stock items, stock groups, stock categories, godowns and units may be created (found <" + tok[2] + ">)")
			}
			top++
			if !self {
				depth++
			}
		case !self:
			depth++
		}
	}
	if top == 0 {
		return errors.New("no master in the request")
	}
	acts := actionRe.FindAllStringSubmatch(xml, -1)
	if len(acts) != top {
		return errors.New("every master must say ACTION=\"Create\", and nothing else may carry an action")
	}
	for _, a := range acts {
		if !strings.EqualFold(a[1], "Create") {
			return errors.New("only ACTION=\"Create\" is allowed (found \"" + a[1] + "\")")
		}
	}
	return nil
}
