# tally-connector-2: Local Tally Agent

A small Windows program that lets the **Excel to TallyPrime Importer** (running in the cloud or on any Docker server)
import into **TallyPrime on this PC**, without opening TallyPrime to the internet.

This project is separate from `tally-connector`. It has its own repository, and it shares no code or configuration
with any other project.

## How it works

```
Browser ──HTTPS──> Importer (cloud) <──WSS (outbound from the PC)── tally-agent.exe ──HTTP 127.0.0.1:<port>──> TallyPrime
```

- The agent **dials out** to the importer over an encrypted WebSocket (`wss://<server>/agent-ws`). This works behind
  NAT, firewalls and changing IP addresses. It needs no inbound port and no port forwarding.
- It talks to TallyPrime **only on 127.0.0.1**, never on other hosts. TallyPrime's port stays private.
- It finds TallyPrime instances by itself: `tally.exe` processes and the ports they listen on, read from Windows
  through the Toolhelp snapshot and `GetExtendedTcpTable`. It then lists the open companies on each instance,
  with their name, GUID, number and data folder, and reports this inventory to the importer.
- It reconnects automatically with exponential backoff (1 s up to 60 s, with jitter). It answers the server's
  heartbeat and drops a link that stays silent for 90 s.

## Security

| Concern | What the agent does |
|---|---|
| Pairing | A one-time code from the browser (10 min, single use) is exchanged for a device credential. The agent then shows a **confirmation code**, which the user types in the browser. Nothing can be imported before that approval. |
| Credential at rest | Encrypted with Windows DPAPI (machine scope, extra entropy), stored in `%ProgramData%\TallyConnector2Agent`. That folder's ACL allows only SYSTEM, Administrators and LocalService. |
| Transport | `wss://` is required. Plain `ws://` is accepted only for a server on this PC (`localhost`), or with `--allow-insecure` for isolated tests. |
| Revocation | Revoking the device in the browser closes the link at once (code 4403), and later handshakes are refused. The agent stops after repeated refusals. |
| What the cloud can ask for | **Read-only exports**: the inline TDL may only declare collections and fields. **Voucher imports with `ACTION="Create"`**, into exactly the verified company, with no TDL and no alter or delete. From version 1.1.0: **master creation** (`master` purpose, `All Masters`, only ledgers, groups, stock items, stock groups, stock categories, godowns and units with `ACTION="Create"`) in exactly the verified company, after the user confirms in the browser. Anything else is refused on the PC. |
| Right company | Before each import the agent lists the open companies again. It checks that the expected company (by GUID, or by number plus data folder) is open on that port and is the only one with that name. It also checks that the XML names exactly that company. If any check fails, nothing is sent. |
| Ambiguous port | If more than one process listens on the port, the request is refused, because it could reach either one. |
| Duplicates | Every import request id is written to a journal (`journal.jsonl`, flushed to disk) **before** it is posted. A repeated id is never posted again; the journaled answer is returned instead. |
| Lost answers | If the link drops after TallyPrime saved a voucher, the importer later asks for the journaled result and shows TallyPrime's real answer, without sending the voucher again. |

The importer reports success only when TallyPrime itself confirms it: CREATED/ALTERED > 0 and no errors,
exceptions or LINEERROR.

## Use

Pair the agent from an **administrator** Command Prompt on the PC that runs TallyPrime:

```bat
tally-agent pair --server https://importer.example.com --code ABCD-EFGH --name "Accounts PC"
rem -> shows a confirmation code: type it on the importer's Devices page

tally-agent install-service      rem start automatically with Windows (service "TallyConnector2Agent", LocalService account)
tally-agent status               rem pairing state + TallyPrime instances and companies found on this PC
tally-agent run                  rem or run in a console window instead of the service
tally-agent uninstall-service
tally-agent unpair               rem delete the credential (also revoke it in the browser)
```

Options for `pair` and `run`:

- `--ports 9000,9001` sets the ports that are always checked (default `9000`).
- `--no-discover` stops the agent from looking for `tally.exe` ports by itself.

In TallyPrime, enable the server under **F1 Help → Settings → Connectivity**: set *TallyPrime acts as* to **Server**
or **Both**. Give each running TallyPrime its own port.

Files kept in `%ProgramData%\TallyConnector2Agent` (or in `TALLY_AGENT_HOME`):

- `config.json`
- `credential.bin` (DPAPI-encrypted)
- `journal.jsonl` and `journal.since`
- `agent.log` (rotated at 10 MB)

## Build and test

```powershell
go test ./...
powershell -ExecutionPolicy Bypass -File build.ps1 -Version 1.0.0   # -> dist\tally-agent.exe, dist\fake-tally.exe, SHA256SUMS.txt
```

Use `Jenkinsfile` for CI: vet, test, build `windows/amd64`, then archive. The agent ships as a Windows program or
service, not as a Docker image. Sign the executable before you distribute it.

The tests never touch a real TallyPrime. They use `internal/faketally`, an in-memory stand-in on a random port.
For manual end-to-end runs, use `fake-tally.exe --port 19001 --company "Demo|guid-demo|100001|C:\Fake\100001"`.
It refuses to use port 9000.

## Limitations

- **Windows only** for discovery, DPAPI and the service. Other systems can run `run` with explicit `--ports`, but the
  credential is then stored without encryption, in a file readable only by its owner.
- `pair`, `install-service` and the first run should be done as administrator, because the data folder is protected.
- The agent cannot see inside TallyPrime beyond what its XML server exports. A company whose GUID TallyPrime does not
  report is matched by company number plus data folder, and never by name alone.
- If the journal file is deleted, the agent's "never received" answers for older requests are not trusted. Those
  vouchers stay *unconfirmed* in the importer until someone checks TallyPrime's Day Book.
