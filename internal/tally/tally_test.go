package tally

import (
	"strings"
	"testing"
)

const vch = `<VOUCHER REMOTEID="XLT-1-a" VCHTYPE="Receipt" ACTION="Create" OBJVIEW="Accounting Voucher View"><DATE>20260401</DATE><ALLLEDGERENTRIES.LIST><LEDGERNAME>Cash</LEDGERNAME></ALLLEDGERENTRIES.LIST></VOUCHER>`

func imp(company, inner string) string {
	return `<ENVELOPE><HEADER><TALLYREQUEST>Import Data</TALLYREQUEST></HEADER><BODY><IMPORTDATA><REQUESTDESC><REPORTNAME>Vouchers</REPORTNAME><STATICVARIABLES>` +
		`<SVCURRENTCOMPANY>` + company + `</SVCURRENTCOMPANY></STATICVARIABLES></REQUESTDESC><REQUESTDATA><TALLYMESSAGE xmlns:UDF="TallyUDF">` + inner +
		`</TALLYMESSAGE></REQUESTDATA></IMPORTDATA></BODY></ENVELOPE>`
}

func TestImportPolicy(t *testing.T) {
	if err := CheckImport(imp("A &amp; B", vch), "A & B"); err != nil {
		t.Fatalf("valid import refused: %v", err)
	}
	bad := map[string]string{
		"other company":  imp("Other", vch),
		"delete":         imp("A", strings.Replace(vch, `ACTION="Create"`, `ACTION="Delete"`, 1)),
		"alter":          imp("A", strings.Replace(vch, `ACTION="Create"`, `ACTION="Alter"`, 1)),
		"no action":      imp("A", strings.Replace(vch, ` ACTION="Create"`, ``, 1)),
		"ledger master":  imp("A", vch+`<LEDGER NAME="X" ACTION="Create"><PARENT>Cash</PARENT></LEDGER>`),
		"master no act":  imp("A", vch+`<LEDGER NAME="X"><PARENT>Cash</PARENT></LEDGER>`),
		"no voucher":     imp("A", ``),
		"tdl":            strings.Replace(imp("A", vch), "<REQUESTDATA>", "<TDL><TDLMESSAGE><FUNCTION NAME=\"x\"/></TDLMESSAGE></TDL><REQUESTDATA>", 1),
		"two companies":  strings.Replace(imp("A", vch), "</STATICVARIABLES>", "<SVCURRENTCOMPANY>B</SVCURRENTCOMPANY></STATICVARIABLES>", 1),
		"export as imp":  CompaniesRequest,
		"masters report": strings.Replace(imp("A", vch), "<REPORTNAME>Vouchers</REPORTNAME>", "<REPORTNAME>All Masters</REPORTNAME>", 1),
	}
	for name, x := range bad {
		company := "A"
		if name == "other company" {
			company = "A"
		}
		if err := CheckImport(x, company); err == nil {
			t.Errorf("%s: should be refused", name)
		}
	}
}

func TestReadPolicy(t *testing.T) {
	if err := CheckRead(CompaniesRequest); err != nil {
		t.Fatalf("companies export refused: %v", err)
	}
	if err := CheckRead(imp("A", vch)); err == nil {
		t.Error("import accepted as read")
	}
	if err := CheckRead(strings.Replace(CompaniesRequest, "<TYPE>Company</TYPE>", "<TYPE>Company</TYPE><FILTER>x</FILTER><SYSTEM TYPE=\"Formulae\" NAME=\"x\">1</SYSTEM>", 1)); err == nil {
		t.Error("custom TDL accepted")
	}
	if err := CheckRead(strings.Replace(CompaniesRequest, "Export", "Export</TALLYREQUEST><X ACTION=\"Delete\"/><TALLYREQUEST>", 1)); err == nil {
		t.Error("action accepted in read")
	}
}

func TestParseAndLocate(t *testing.T) {
	body := `<COMPANY NAME="A &amp; Co" RESERVEDNAME=""><NAME>A &amp; Co</NAME><GUID TYPE="String">g-1</GUID><COMPANYNUMBER> 100001</COMPANYNUMBER><DESTINATION>D:\T\1</DESTINATION></COMPANY>` +
		`<COMPANY NAME="B"><GUID>g-2</GUID></COMPANY><COMPANY NAME="a &amp; co"><GUID>g-3</GUID></COMPANY>`
	cs := ParseCompanies(body)
	if len(cs) != 3 || cs[0].Name != "A & Co" || cs[0].GUID != "g-1" || cs[0].Number != "100001" || cs[0].DataPath != `D:\T\1` {
		t.Fatalf("parse: %+v", cs)
	}
	if _, err := Locate(cs, Company{Name: "B", GUID: "g-2"}); err != nil {
		t.Errorf("B: %v", err)
	}
	if _, err := Locate(cs, Company{Name: "A & Co", GUID: "g-1"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("same-name companies must be ambiguous, got %v", err)
	}
	if _, err := Locate(cs, Company{Name: "B", GUID: "g-9"}); err == nil {
		t.Error("unknown GUID accepted")
	}
	if _, err := Locate(cs, Company{Name: "B"}); err == nil {
		t.Error("name-only match accepted")
	}
	if _, err := Locate(cs, Company{Name: "B renamed", GUID: "g-2"}); err == nil {
		t.Error("renamed company accepted")
	}
}

func TestDecode(t *testing.T) {
	if got := Decode([]byte{0xFF, 0xFE, 'A', 0, 'B', 0}); got != "AB" {
		t.Errorf("utf16le bom: %q", got)
	}
	if got := Decode([]byte("<X>\x04ok</X>")); got != "<X>ok</X>" {
		t.Errorf("control chars: %q", got)
	}
}

func masters(company, inner string) string {
	return `<ENVELOPE><HEADER><TALLYREQUEST>Import Data</TALLYREQUEST></HEADER><BODY><IMPORTDATA><REQUESTDESC><REPORTNAME>All Masters</REPORTNAME><STATICVARIABLES>` +
		`<SVCURRENTCOMPANY>` + company + `</SVCURRENTCOMPANY></STATICVARIABLES></REQUESTDESC><REQUESTDATA><TALLYMESSAGE xmlns:UDF="TallyUDF">` + inner +
		`</TALLYMESSAGE></REQUESTDATA></IMPORTDATA></BODY></ENVELOPE>`
}

func TestMasterPolicy(t *testing.T) {
	ledger := `<LEDGER NAME="New Customer" ACTION="Create"><NAME.LIST TYPE="String"><NAME>New Customer</NAME></NAME.LIST><PARENT>Sundry Debtors</PARENT></LEDGER>`
	unit := `<UNIT NAME="Box" ACTION="Create"><NAME>Box</NAME><ISSIMPLEUNIT>Yes</ISSIMPLEUNIT></UNIT>`
	if err := CheckMaster(masters("Demo", ledger+unit), "Demo"); err != nil {
		t.Fatalf("valid master creation refused: %v", err)
	}
	bad := map[string]string{
		"alter":         masters("Demo", strings.Replace(ledger, "Create", "Alter", 1)),
		"delete":        masters("Demo", strings.Replace(ledger, "Create", "Delete", 1)),
		"no action":     masters("Demo", strings.Replace(ledger, ` ACTION="Create"`, "", 1)),
		"voucher":       masters("Demo", vch),
		"company type":  masters("Demo", `<COMPANY NAME="X" ACTION="Create"></COMPANY>`),
		"other company": masters("Other", ledger),
		"tdl":           strings.Replace(masters("Demo", ledger), "<REQUESTDATA>", "<TDL><TDLMESSAGE/></TDL><REQUESTDATA>", 1),
		"voucher rpt":   strings.Replace(masters("Demo", ledger), "All Masters", "Vouchers", 1),
		"empty":         masters("Demo", ""),
	}
	for name, x := range bad {
		if err := CheckMaster(x, "Demo"); err == nil {
			t.Errorf("%s: should be refused", name)
		}
	}
	if err := CheckImport(masters("Demo", ledger), "Demo"); err == nil {
		t.Error("master creation must not pass as a voucher import")
	}
}

// Orders (ORDERDUEDATE carries attributes) and stock journals (INVENTORYENTRIESIN/OUT) are voucher imports like any other.
func TestImportPolicyAllowsOrdersAndStockJournals(t *testing.T) {
	order := `<VOUCHER REMOTEID="XL-1" VCHTYPE="Purchase Order" ACTION="Create" OBJVIEW="Invoice Voucher View"><DATE>20261224</DATE>` +
		`<ALLINVENTORYENTRIES.LIST><STOCKITEMNAME>PRODUCT</STOCKITEMNAME><BATCHALLOCATIONS.LIST><BATCHNAME>Primary Batch</BATCHNAME>` +
		`<ORDERNO>PO-0001</ORDERNO><ORDERDUEDATE JD="46379" P="31-Dec-26">31-Dec-26</ORDERDUEDATE></BATCHALLOCATIONS.LIST></ALLINVENTORYENTRIES.LIST></VOUCHER>`
	journal := `<VOUCHER REMOTEID="XL-2" VCHTYPE="Stock Journal" ACTION="Create" OBJVIEW="Consumption Voucher View"><DATE>20261224</DATE>` +
		`<INVENTORYENTRIESOUT.LIST><STOCKITEMNAME>PRODUCT</STOCKITEMNAME></INVENTORYENTRIESOUT.LIST>` +
		`<INVENTORYENTRIESIN.LIST><STOCKITEMNAME>PRODUCT</STOCKITEMNAME></INVENTORYENTRIESIN.LIST></VOUCHER>`
	for name, v := range map[string]string{"order": order, "stock journal": journal} {
		if err := CheckImport(imp("Demo", v), "Demo"); err != nil {
			t.Fatalf("%s refused: %v", name, err)
		}
	}
}
