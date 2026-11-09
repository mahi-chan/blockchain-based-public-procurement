#!/usr/bin/env python3
"""Static checks for network/ (Phases 1-2). Needs no Docker daemon and no Fabric binaries.

Run: python3 network/tests/static_check.py
Exits non-zero if any check fails. Requires PyYAML (python3 -c "import yaml").
"""
import glob
import os
import re
import shutil
import subprocess
import sys

import yaml

NET = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
ROOT = os.path.dirname(NET)
failures = []
passed = 0


def check(name, ok, detail=""):
    global passed
    if ok:
        passed += 1
        print(f"ok    {name}")
    else:
        failures.append(name)
        print(f"FAIL  {name} {detail}")


def load(path):
    with open(os.path.join(NET, path)) as f:
        return yaml.safe_load(f)


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


ORGS = ["bppa", "bcc", "cag", "acc", "civil", "bb", "finance", "lged"]
APP_MSP = {"bppa": "BPPAMSP", "bcc": "BCCMSP", "cag": "CAGMSP", "acc": "ACCMSP", "civil": "CivilMSP",
           "bb": "BankOracleMSP", "finance": "FinanceMSP", "lged": "LGEDMSP"}
ORD = ["bppa", "bcc", "cag", "acc", "civil", "bb", "finance"]
ORD_MSP = {"bppa": "BPPAOrdererMSP", "bcc": "BCCOrdererMSP", "cag": "CAGOrdererMSP", "acc": "ACCOrdererMSP",
           "civil": "CivilOrdererMSP", "bb": "BBOrdererMSP", "finance": "FinanceOrdererMSP"}
PEER_ORGS = ["bppa", "bcc", "cag", "acc", "civil", "lged"]
PEER_PORT = {"bppa": 7051, "bcc": 8051, "cag": 9051, "acc": 10051, "civil": 11051, "lged": 14051}
CA_PORT = {"bppa": 7054, "bcc": 8054, "cag": 9054, "acc": 10054, "civil": 11054, "bb": 12054, "finance": 13054,
           "lged": 14054}
ORD_PORT = {"bppa": 7050, "bcc": 8050, "cag": 9050, "acc": 10050, "civil": 11050, "bb": 12050, "finance": 13050}

# ---- shell scripts ---------------------------------------------------------
scripts = sorted(glob.glob(os.path.join(NET, "*.sh")) + glob.glob(os.path.join(NET, "scripts", "*.sh")))
check("shell scripts exist (network.sh env.sh scripts/{lib,crypto,channel,enroll}.sh)",
      {os.path.basename(s) for s in scripts} >= {"network.sh", "env.sh", "lib.sh", "crypto.sh", "channel.sh", "enroll.sh"})
for s in scripts:
    r = run(["bash", "-n", s])
    check(f"bash -n {os.path.relpath(s, ROOT)}", r.returncode == 0, r.stderr)
    if os.path.basename(s) != "env.sh":  # env.sh is sourced into interactive shells: no set -e
        txt = open(s).read()
        check(f"set -euo pipefail in {os.path.relpath(s, ROOT)}", "set -euo pipefail" in txt)
if shutil.which("shellcheck"):
    r = run(["shellcheck", "-x", "-S", "warning"] + scripts)
    check("shellcheck", r.returncode == 0, r.stdout)
else:
    print("skip  shellcheck (not installed)")

# ---- .env / secrets hygiene ------------------------------------------------
env = {}
envp = os.path.join(NET, "versions.env")
if os.path.exists(envp):
    for line in open(envp):
        line = line.strip()
        if line and not line.startswith("#") and "=" in line:
            k, v = line.split("=", 1)
            env[k] = v
for k, want in [("FABRIC_VERSION", "3.1.5"), ("CA_VERSION", "1.5.22")]:
    check(f"versions.env {k}={want}", env.get(k) == want, str(env.get(k)))
for k in ["COUCHDB_VERSION", "KUBO_VERSION", "ALPINE_VERSION"]:
    v = env.get(k, "")
    check(f"versions.env {k} pinned to exact tag", bool(re.fullmatch(r"v?\d+\.\d+(\.\d+)?", v)), v)
check("versions.env pins every image by digest (sha256)", all(re.fullmatch(r"sha256:[0-9a-f]{64}", env.get(k, "")) for k in
      ["FABRIC_PEER_DIGEST", "FABRIC_ORDERER_DIGEST", "FABRIC_CA_DIGEST", "COUCHDB_DIGEST", "KUBO_DIGEST"]))
check("versions.env has no latest/release tags", not any(v in ("latest", "release") for v in env.values()))
check("versions.env has no secrets", not any(re.search(r"PASS|SECRET|PASSWORD", k) for k in env))
ex = os.path.join(NET, "env.local.example")
check("env.local.example exists", os.path.exists(ex))
if os.path.exists(ex):
    exenv = dict(l.strip().split("=", 1) for l in open(ex) if "=" in l and not l.startswith("#"))
    need = {"COUCHDB_USER", "COUCHDB_PASSWORD", "CA_ADMIN_USER"} | {f"CA_ADMIN_PASS_{o.upper()}" for o in ORGS}
    check("env.local.example defines every secret variable", need <= set(exenv), str(need - set(exenv)))
gi = open(os.path.join(ROOT, ".gitignore")).read().splitlines()
for p in ["network/organizations/", "network/channel-artifacts/", "network/.env.local"]:
    check(f".gitignore has {p}", p in gi)
tracked = run(["git", "ls-files", "network"], cwd=ROOT).stdout.split()
check("no generated material tracked", not any(t.startswith(("network/organizations/", "network/channel-artifacts/"))
                                               or t.endswith(".env.local") for t in tracked))

# ---- users.csv equals the plan --------------------------------------------
plan = open(os.path.join(ROOT, "docs", "IMPLEMENTATION_PLAN.md")).read()
m = re.search(r"```\n(bppa,registrar1,.*?)```", plan, re.S)
users_path = os.path.join(NET, "users.csv")
if m and os.path.exists(users_path):
    ulines = [l for l in open(users_path).read().split("\n") if l]
    plan_lines = [l for l in m.group(1).strip().split("\n") if l]
    check("users.csv contains every row of docs/IMPLEMENTATION_PLAN.md", set(plan_lines) <= set(ulines))
    check("users.csv adds exactly the D1 opening-committee users acc/toc-acc and bcc/toc-bcc",
          set(ulines) - set(plan_lines) == {"acc,toc-acc,TOC_MEMBER,", "bcc,toc-bcc,TOC_MEMBER,"})
    rows = [l.split(",") for l in ulines]
    check("users.csv: 24 rows of 4 columns", len(rows) == 24 and all(len(r) == 4 for r in rows))
else:
    check("users.csv matches docs/IMPLEMENTATION_PLAN.md", False, "missing users.csv or plan block")

raw_ct = open(os.path.join(NET, "configtx.yaml")).read()
# ---- per-org bootstrap (replaces cryptogen) -------------------------------
bs = open(os.path.join(NET, "scripts", "org-bootstrap.sh")).read()
check("crypto.sh/network.sh no longer call cryptogen",
      not any(re.search(r"cryptogen\b", re.sub(r"#.*", "", open(os.path.join(NET, f)).read())) for f in ("scripts/crypto.sh", "network.sh")))
check("crypto-config.yaml removed", not os.path.exists(os.path.join(NET, "crypto-config.yaml")))
check("crypto.sh runs org-bootstrap.sh per org", "org-bootstrap.sh" in open(os.path.join(NET, "scripts", "crypto.sh")).read())
check("org-bootstrap.sh: P-256, SHA-256, NodeOUs, private-key self-check, openssl verify",
      all(x in bs for x in ("ec_paramgen_curve:P-256", "-sha256", "OrganizationalUnitIdentifier: orderer", "PRIVATE KEY", "openssl verify")))
check(".gitignore has network/exchange/", "network/exchange/" in gi)
check("configtx.yaml reads public material from exchange/ only", "organizations/" not in raw_ct.replace("exchange/", ""))
exd = os.path.join(NET, "exchange")
leak = [os.path.join(r, f) for r, _, fs in os.walk(exd) for f in fs
        if f.endswith(".key") or f == "priv_sk" or "PRIVATE KEY" in open(os.path.join(r, f), errors="ignore").read()]
check("exchange/ has no private keys", not leak, str(leak))

# ---- configtx.yaml ---------------------------------------------------------
try:
    raw = open(os.path.join(NET, "configtx.yaml")).read()
    ct = yaml.safe_load(raw)
    orgs = {o["Name"]: o for o in ct["Organizations"]}
    check("configtx: 15 organizations", len(orgs) == 15, str(len(orgs)))
    check("configtx: MSP ids", {o["ID"] for o in orgs.values()} == set(APP_MSP.values()) | set(ORD_MSP.values()))
    anchors = [o["ID"] for o in orgs.values() if o.get("AnchorPeers")]
    check("configtx: anchor peers on the 6 peer orgs", sorted(anchors) == sorted(APP_MSP[k] for k in PEER_ORGS), str(anchors))
    check("configtx: OrdererEndpoints on the 7 orderer orgs",
          sorted(o["ID"] for o in orgs.values() if o.get("OrdererEndpoints")) == sorted(ORD_MSP.values()))
    prof = ct["Profiles"]["ProcurementChannel"]
    check("configtx: profile app group = 8 app orgs", len(prof["Application"]["Organizations"]) == 8)
    check("configtx: profile orderer group = 7 orderer orgs", len(prof["Orderer"]["Organizations"]) == 7)
    od = prof["Orderer"]
    check("configtx: OrdererType BFT", od["OrdererType"] == "BFT")
    check("configtx: BatchTimeout 1s, MaxMessageCount 50", od["BatchTimeout"] == "1s" and od["BatchSize"]["MaxMessageCount"] == 50)
    cm = od["ConsenterMapping"]
    check("configtx: 7 consenters, ids 1..7", [c["ID"] for c in cm] == list(range(1, 8)))
    check("configtx: consenter mapping complete",
          all({"Host", "Port", "MSPID", "Identity", "ClientTLSCert", "ServerTLSCert"} <= set(c) for c in cm))
    check("configtx: consenter hosts/MSPs in plan order",
          [(c["Host"], c["MSPID"]) for c in cm] == [(f"orderer.ord-{k}.pcbd.bd", ORD_MSP[k]) for k in ORD])
    check("configtx: BFT with exactly 7 consenters (BlockValidation ANY Writers is only safe under BFT quorum n=7, f=2, Q=5)",
          od["OrdererType"] == "BFT" and len(cm) == 7 and prof["Orderer"]["Policies"]["BlockValidation"]["Rule"] == "ANY Writers")
    check("configtx: SmartBFT section", "SmartBFT" in od)
    check("configtx: BlockValidation ImplicitMeta ANY Writers (Fabric 3.1.5 configtxgen rejects ImplicitOrderer)",
          od["Policies"]["BlockValidation"] == {"Type": "ImplicitMeta", "Rule": "ANY Writers"})
    check("configtx: orderer Admins = OutOf(5, 7 orderer admins)",
          od["Policies"]["Admins"]["Rule"] == "OutOf(5, " + ", ".join(f"'{ORD_MSP[k]}.admin'" for k in ORD) + ")",
          od["Policies"]["Admins"]["Rule"])
    app = prof["Application"]
    adm_want = ("AND('BPPAMSP.admin', 'CAGMSP.admin', 'ACCMSP.admin', "
                "OutOf(2, 'BCCMSP.admin', 'CivilMSP.admin', 'BankOracleMSP.admin', 'FinanceMSP.admin', 'LGEDMSP.admin'))")
    check("configtx: application Admins policy (5 of 8 orgs)", app["Policies"]["Admins"]["Rule"] == adm_want,
          app["Policies"]["Admins"]["Rule"])
    end_want = "AND('BPPAMSP.peer', 'CAGMSP.peer', 'ACCMSP.peer', OutOf(2, 'BCCMSP.peer', 'LGEDMSP.peer'))"
    for p in ("LifecycleEndorsement", "Endorsement"):
        check(f"configtx: application {p} policy (5 of 8 orgs, observer excluded)",
              app["Policies"][p]["Rule"] == end_want, app["Policies"][p]["Rule"])
    check("configtx: observer Civil never in an endorsement policy",
          "Civil" not in app["Policies"]["Endorsement"]["Rule"] + app["Policies"]["LifecycleEndorsement"]["Rule"])

    # Fabric lets one signing identity satisfy only one principal: a principal listed outside an OutOf
    # must not be repeated inside it, and the policy must be satisfiable by the distinct orgs available.
    def principals(rule):
        return re.findall(r"'([A-Za-z]+\.(?:peer|admin))'", rule)

    def distinct_ok(rule, available):
        m = re.fullmatch(r"AND\((.*), OutOf\((\d+), (.*)\)\)", rule)
        if not m:
            return False
        mandatory, k, pool = principals(m.group(1)), int(m.group(2)), principals(m.group(3))
        return (not set(mandatory) & set(pool)) and len(set(pool)) >= k and len(set(mandatory)) == len(mandatory) \
            and len(set(mandatory)) + k <= available

    for name, rule, avail in [("Admins", app["Policies"]["Admins"]["Rule"], 8),
                              ("Endorsement", app["Policies"]["Endorsement"]["Rule"], 6),
                              ("LifecycleEndorsement", app["Policies"]["LifecycleEndorsement"]["Rule"], 6)]:
        check(f"configtx: {name} mandatory principals not repeated in OutOf pool, satisfiable by distinct orgs",
              distinct_ok(rule, avail), rule)
    bppa_read = next(o for o in orgs.values() if o["ID"] == "BPPAMSP")["Policies"]["Readers"]["Rule"]
    check("configtx D2: BPPA Readers exclude plain clients (bidders); Writers keep member",
          "member" not in bppa_read and "BPPAMSP.peer" in bppa_read and "BPPAMSP.admin" in bppa_read)
    acl = app.get("ACLs", {})
    check("configtx D2: block-exposing ACLs on Readers, gateway commit status on Writers",
          acl.get("gateway/CommitStatus") == "/Channel/Application/Writers"
          and all(acl.get(k) == "/Channel/Application/Readers" for k in
                  ("qscc/GetBlockByNumber", "qscc/GetBlockByHash", "qscc/GetBlockByTxID", "qscc/GetChainInfo",
                   "qscc/GetTransactionByID", "event/Block", "event/FilteredBlock", "gateway/ChaincodeEvents")))
    check("configtx: SmartBFT RequestBatchMaxBytes", od["SmartBFT"].get("RequestBatchMaxBytes") == 10485760)
    check("configtx: capabilities (channel V3_0 for BFT)", "V3_0" in prof["Capabilities"])
    check("configtx: channel Readers/Writers ImplicitMeta ANY",
          all(prof["Policies"][p]["Type"] == "ImplicitMeta" and prof["Policies"][p]["Rule"].startswith("ANY")
              for p in ("Readers", "Writers")))
except Exception as e:  # noqa: BLE001
    check("configtx.yaml parses and matches plan", False, repr(e))

# ---- compose files ---------------------------------------------------------
ENVFILES = ["--env-file", os.path.join(NET, "versions.env"), "--env-file", os.path.join(NET, "env.local.example")]
for f in ["compose/compose-net.yaml", "compose/compose-ca.yaml"]:
    p = os.path.join(NET, f)
    if not os.path.exists(p):
        check(f"{f} exists", False)
        continue
    r = run(["docker", "compose"] + ENVFILES + ["-f", p, "config", "-q"])
    check(f"docker compose config -q {f}", r.returncode == 0, r.stderr)
    d = yaml.safe_load(open(p))
    svcs = d["services"]
    for name, s in svcs.items():
        problems = []
        img = s.get("image", "")
        if ":" not in img or img.endswith((":latest", ":release")):
            problems.append("unpinned image")
        if "@${" not in img:
            problems.append("image not pinned by digest")
        if s.get("cap_drop") != ["ALL"] or "no-new-privileges:true" not in (s.get("security_opt") or []):
            problems.append("cap_drop ALL / no-new-privileges missing")
        if "couchdb" not in name and s.get("read_only") is not True:
            problems.append("root filesystem not read-only")
        for port in s.get("ports", []):
            if not str(port).startswith("127.0.0.1:"):
                problems.append(f"port {port} not bound to 127.0.0.1")
        for key in ("healthcheck", "restart", "mem_limit"):
            if key not in s:
                problems.append(f"no {key}")
        if "pcbd" not in (s.get("networks") or {}):
            problems.append("not on network pcbd")
        if re.search(r"(PASSWORD|PASS)\s*[:=]\s*[^$\s'\"]", yaml.dump(s.get("environment", {}))) and "${" not in yaml.dump(s.get("environment", {})):
            problems.append("hard-coded credential")
        check(f"{f}: service {name} hardened", not problems, "; ".join(problems))
    txt = open(p).read()
    check(f"{f}: no literal admin passwords", not re.search(r"adminpw|password\s*:\s*[A-Za-z0-9]", txt, re.I))

for f in ("compose-net.yaml",):
    ftxt = open(os.path.join(NET, "compose", f)).read()
    check("compose-net: operations endpoints require client certificates (mTLS)",
          'CLIENTAUTHREQUIRED: "false"' not in ftxt and ftxt.count('OPERATIONS_TLS_CLIENTAUTHREQUIRED: "true"') == 2)

net = os.path.join(NET, "compose", "compose-net.yaml")
if os.path.exists(net):
    s = yaml.safe_load(open(net))["services"]
    check("compose-net: 7 orderers + 6 peers + couchdb.bppa (14 services)", len(s) == 14, str(len(s)))
    check("compose-net: orderer container names",
          [n for n in s if n.startswith("orderer.")] == [f"orderer.ord-{k}.pcbd.bd" for k in ORD])
    for k in ORD:
        pm = s[f"orderer.ord-{k}.pcbd.bd"]["ports"]
        check(f"compose-net: orderer {k} ports {ORD_PORT[k]}/{ORD_PORT[k]+3}",
              f"127.0.0.1:{ORD_PORT[k]}:7050" in pm and f"127.0.0.1:{ORD_PORT[k]+3}:7053" in pm, str(pm))
        env_ = s[f"orderer.ord-{k}.pcbd.bd"]["environment"]
        check(f"compose-net: orderer {k} admin mTLS + BOOTSTRAPMETHOD none",
              str(env_.get("ORDERER_ADMIN_TLS_CLIENTAUTHREQUIRED")).lower() == "true"
              and env_.get("ORDERER_GENERAL_BOOTSTRAPMETHOD") == "none"
              and str(env_.get("ORDERER_CHANNELPARTICIPATION_ENABLED")).lower() == "true")
    for k in PEER_ORGS:
        sv = s[f"peer0.{k}.pcbd.bd"]
        check(f"compose-net: peer {k} port {PEER_PORT[k]}", f"127.0.0.1:{PEER_PORT[k]}:7051" in sv["ports"])
        e = sv["environment"]
        check(f"compose-net: peer {k} TLS + gossip endpoints + MSP",
              str(e.get("CORE_PEER_TLS_ENABLED")).lower() == "true" and e.get("CORE_PEER_LOCALMSPID") == APP_MSP[k]
              and e.get("CORE_PEER_GOSSIP_EXTERNALENDPOINT") == f"peer0.{k}.pcbd.bd:7051"
              and e.get("CORE_PEER_GOSSIP_BOOTSTRAP") == f"peer0.{k}.pcbd.bd:7051")
        check(f"compose-net: peer {k} state DB", (e.get("CORE_LEDGER_STATE_STATEDATABASE") == "CouchDB") == (k == "bppa"))
    check("compose-net: CouchDB only for bppa, creds from env", "couchdb.bppa" in s
          and "${COUCHDB_PASSWORD" in yaml.dump(s["peer0.bppa.pcbd.bd"]["environment"]))
    check("compose-net: CouchDB not published to host", "ports" not in s["couchdb.bppa"])

ca = os.path.join(NET, "compose", "compose-ca.yaml")
if os.path.exists(ca):
    s = yaml.safe_load(open(ca))["services"]
    check("compose-ca: 8 CA servers", sorted(s) == sorted(f"ca.{k}.pcbd.bd" for k in ORGS))
    for k in ORGS:
        sv = s[f"ca.{k}.pcbd.bd"]
        check(f"compose-ca: {k} port {CA_PORT[k]} + TLS on",
              f"127.0.0.1:{CA_PORT[k]}:7054" in sv["ports"]
              and str(sv["environment"].get("FABRIC_CA_SERVER_TLS_ENABLED")).lower() == "true")

# ---- network.sh entry point ------------------------------------------------
nsh = os.path.join(NET, "network.sh")
if os.path.exists(nsh):
    txt = open(nsh).read()
    for sub in ["up", "channel", "enroll", "deploy", "smoke", "down"]:
        check(f"network.sh handles '{sub}'", re.search(rf"^\s*{sub}\)", txt, re.M) is not None)
    check("network.sh deploy/smoke call scripts/deploy-cc.sh and scripts/smoke.sh",
          "scripts/deploy-cc.sh" in txt and "scripts/smoke.sh" in txt and "not implemented" not in txt)
    dsh = open(os.path.join(NET, "scripts", "deploy-cc.sh")).read()
    ssh = open(os.path.join(NET, "scripts", "smoke.sh")).read()
    check("deploy-cc.sh: signature policy BPPA AND BCC, sequence 1, version 1.0",
          "AND('BPPAMSP.peer','BCCMSP.peer')" in dsh and "CC_SEQUENCE=1" in dsh and "CC_VERSION=1.0" in dsh)
    check("deploy-cc.sh: mutual TLS connection.json, SAN procurechain-ccaas, demo build tag",
          "client_auth_required=true" in dsh and "subjectAltName=DNS:procurechain-ccaas" in dsh and "GO_TAGS=demotime" in dsh)
    check("deploy-cc.sh: all 6 peers install and approve, 5 lifecycle orgs commit",
          'for k in "${PEER_ORGS[@]}"' in dsh and "APPROVERS=(bppa cag acc bcc lged)" in dsh)
    check("smoke.sh: checks TENDER and AWARD key-level policies on real peers",
          ssh.count("ENDORSEMENT_POLICY_FAILURE") >= 3 and "award-accept-cag" in ssh and "sbe-reject-no-bppa" in ssh)
    ccp = os.path.join(NET, "compose", "compose-cc.yaml")
    cctxt = open(ccp).read()
    ccs = yaml.safe_load(cctxt)["services"]
    check("compose-cc: one CCaaS service per peer org (6)", sorted(ccs) == sorted(f"procurechain-ccaas-{k}" for k in PEER_ORGS))
    check("compose-cc: pcbd network only, no published port, own TLS dir and package ID per org, read-only, cap_drop ALL",
          all(c["networks"] == ["pcbd"] and "ports" not in c and c["read_only"] is True and c["cap_drop"] == ["ALL"]
              and {"CHAINCODE_TLS_KEY_FILE", "CHAINCODE_TLS_CERT_FILE", "CHAINCODE_CLIENT_CA_FILE", "CHAINCODE_ID"} <= set(c["environment"])
              and f"ccaas-tls/{n.rsplit('-', 1)[1]}/server.key" in "".join(c["volumes"])
              and f"CHAINCODE_ID_{n.rsplit('-', 1)[1].upper()}" in c["environment"]["CHAINCODE_ID"]
              for n, c in ccs.items()))
    check("compose-cc: image has no default (a bare `compose up` must not start the demo build)",
          "CC_MODE" not in cctxt and "${CC_IMAGE:?" in cctxt and ":-demo" not in cctxt)
    r = run(["docker", "compose"] + ENVFILES + ["-f", ccp, "config", "-q"], env={**os.environ, "CC_IMAGE": "procurechain-ccaas:demo"})
    check("docker compose config -q compose/compose-cc.yaml", r.returncode == 0, r.stderr)
    check("deploy-cc.sh: package label carries mode + image ID, one package/TLS CA per org, demo-over-real refused",
          'CC_LABEL="${CC_NAME}_${CC_VERSION}_${MODE}_${IMG_ID:0:12}"' in dsh and "ccaas-tls" in dsh and "gen_org_tls" in dsh
          and "refusing to deploy a ${MODE^^} image" in dsh and '"$MODE" != real' in dsh and "_real_" in dsh)
    check("deploy-cc.sh: committed() tells 'not committed' from a failed query",
          "NOT 'not committed'" in dsh and "namespace $CC_NAME is not defined" in dsh and "|| true" not in re.search(r"committed\(\) \{.*?^\}", dsh, re.S | re.M).group(0))
    check("smoke.sh: no fixed sleeps (bounded polling only)", not re.search(r"^\s*sleep ([2-9]|[0-9]{2,})\s*$", ssh, re.M) and "wait_sync" in ssh and "cert_expiry_check" in ssh)
    check("network.sh: reenroll and backup subcommands exist with their scripts",
          all(os.path.exists(os.path.join(NET, "scripts", f)) for f in ("reenroll.sh", "backup.sh")) and "reenroll)" in txt and "backup)" in txt)
    e2e = open(os.path.join(ROOT, "app", "e2e", "e2e_test.go")).read()
    check("e2e: smoke PASS count is not hard-coded", "!= 19" not in e2e and "all checks passed" in e2e)
    r = run(["bash", nsh, "bogus"])
    check("network.sh unknown subcommand prints usage, exit 1", r.returncode == 1 and "usage" in (r.stdout + r.stderr).lower())


# ---- review fixes ------------------------------------------------------------
envsh = open(os.path.join(NET, "env.sh")).read()
check("osnList requires Status: 200 and jq -e consensusRelation", "Status: 200" in envsh and "jq -e .consensusRelation" in envsh)
check("osnJoin accepts only 201 (or 405 already exists)", "Status: 201" in envsh and "Status: 405" in envsh)
chsh = open(os.path.join(NET, "scripts", "channel.sh")).read()
check("channel.sh: peer channel list captured before grep (no SIGPIPE)", not re.search(r"peer channel list[^\n|]*\|(?!\|)", chsh))
ensh = open(os.path.join(NET, "scripts", "enroll.sh")).read()
check("enroll.sh copies CA cert into user MSP cacerts", "cacerts/ca.$d-cert.pem" in ensh)
check("enroll.sh removes fabric-ca-client-config.yaml", "fabric-ca-client-config.yaml" in ensh)
nsh_txt = open(os.path.join(NET, "network.sh")).read()
check("down continues without Docker daemon", "docker unreachable" in nsh_txt.lower())
check("network.sh checks compose >= 2.17", "2.17" in open(os.path.join(NET, "scripts", "lib.sh")).read())
cat = os.path.join(NET, "compose", "compose-ca.yaml")
if os.path.exists(cat):
    ctxt = open(cat).read()
    check("compose-ca: no bootstrap password in command/environment", "CA_ADMIN_PASS" not in ctxt and "-b " not in ctxt)
    check("compose-ca: server config mounted read-only", "fabric-ca-server-config.yaml:ro" in ctxt)
crs = open(os.path.join(NET, "scripts", "crypto.sh")).read()
check("crypto.sh generates restricted per-CA server config",
      "hf.Registrar.Roles: client" in crs and "hf.IntermediateCA: false" in crs and "hf.GenCRL: false" in crs
      and "role,bidderId" in crs)
check("gitignore covers generated CA configs (under organizations/)", "network/organizations/" in gi)
if os.path.exists(net):
    nm = yaml.safe_load(open(net))["services"]
    check("compose-net: orderer mem_limit defaults to 512m (CI profile may lower it)", all(v["mem_limit"] == "${MEM_ORDERER:-512m}" for n, v in nm.items() if n.startswith("orderer.")))


# ---- round 3 -------------------------------------------------------------------
import tempfile

for f in ["compose-net.yaml", "compose-ca.yaml"]:
    for name, sv in yaml.safe_load(open(os.path.join(NET, "compose", f)))["services"].items():
        if name.startswith("couchdb"):
            continue
        t = sv["healthcheck"]["test"]
        if name.startswith("ca."):
            ok = (t[:3] == ["CMD", "fabric-ca-client", "getcainfo"] and "https://127.0.0.1:7054" in t
                  and "--tls.certfiles" in t and "-H" in t)
        else:
            ok = t[:3] == ["CMD", "bash", "-c"] and t[3] == "exec 3<>/dev/tcp/127.0.0.1/9443"
        check(f"healthcheck {name}: no wget/nc (images lack them): bash /dev/tcp (node) or getcainfo (CA)", ok, str(t))

# render the real crypto.sh CA-config heredoc and compare with the compose mount targets
with tempfile.TemporaryDirectory() as td:
    fn = re.search(r"^gen_ca_config\(\) \{.*?^\}", open(os.path.join(NET, "scripts", "crypto.sh")).read(), re.S | re.M).group(0)
    script = (f'set -euo pipefail\nORG_DIR={td}\nENV_LOCAL=/nonexistent\nCA_ADMIN_USER=testadmin\nCA_ADMIN_PASS_BPPA=testpass\n'
              'orgDomain() { echo "$1.pcbd.bd"; }\n' + fn + '\ngen_ca_config bppa\n')
    r = run(["bash", "-c", script])
    cfgp = os.path.join(td, "peerOrganizations", "bppa.pcbd.bd", "ca-server", "fabric-ca-server-config.yaml")
    check("CA config heredoc renders", r.returncode == 0 and os.path.exists(cfgp), r.stderr)
    if os.path.exists(cfgp):
        cfg = yaml.safe_load(open(cfgp))
        ident = cfg["registry"]["identities"][0]
        check("CA config: bootstrap identity from env values, type client",
              ident["name"] == "testadmin" and ident["pass"] == "testpass" and ident["type"] == "client")
        check("CA config: registrar attrs restricted",
              ident["attrs"] == {"hf.Registrar.Roles": "client", "hf.Registrar.Attributes": "role,bidderId",
                                 "hf.Revoker": False, "hf.IntermediateCA": False, "hf.GenCRL": False,
                                 "hf.AffiliationMgr": False}, str(ident["attrs"]))
        check("CA config: TLS enabled, default maxenrollments 1", cfg["tls"]["enabled"] is True and cfg["registry"]["maxenrollments"] == 1)
        check("CA config: file mode 600", oct(os.stat(cfgp).st_mode & 0o777) == "0o600")
        mounts = [m.split(":")[1] for m in yaml.safe_load(open(ca))["services"]["ca.bppa.pcbd.bd"]["volumes"] if ":" in m]
        check("CA config: cert/key paths are compose mount targets",
              all(x in mounts for x in (cfg["tls"]["certfile"], cfg["tls"]["keyfile"], cfg["ca"]["certfile"], cfg["ca"]["keyfile"])),
              str(mounts))
        check("CA config: mounted at the server's default config path",
              "/var/hyperledger/fabric-ca-server/fabric-ca-server-config.yaml" in mounts)

check("osnadmin 5xx and 404 are retryable (rc 2)", "Status: 5" in envsh and "Status: 404" in envsh)
check("enroll.sh builds attrs from an array", "al+=(" in ensh and 'IFS=,' in ensh)
check("enroll.sh enrolls into a temp dir then mv", "mktemp -d" in ensh and 'mv "$tmp/msp" "$msp"' in ensh)
check("enroll.sh hints identity modify for half-enrolled users", "identity modify" in ensh)
check("load_env_local does not export secrets", "set -a" not in re.search(r"load_env_local\(\) \{.*?^\}", open(os.path.join(NET, "scripts", "lib.sh")).read(), re.S | re.M).group(0))
check("down keeps organizations/ and .env.local when Docker unreachable",
      re.search(r"NOT removed.*?return 0", nsh_txt, re.S) is not None)
check("configtx documents the availability trade-off", "--signature-policy" in open(os.path.join(NET, "configtx.yaml")).read())
check("README documents trade-off and CA password rotation",
      "--signature-policy" in open(os.path.join(NET, "README.md")).read() and "rotat" in open(os.path.join(NET, "README.md")).read().lower())

# ---- Phase 5: IPFS (Kubo) ----------------------------------------------------------
ipfs_p = os.path.join(NET, "compose", "compose-ipfs.yaml")
check("compose-ipfs.yaml exists", os.path.exists(ipfs_p))
if os.path.exists(ipfs_p):
    r = run(["docker", "compose", "--env-file", os.path.join(NET, "versions.env"), "-f", ipfs_p, "config", "-q"])
    check("docker compose config -q compose/compose-ipfs.yaml (versions.env only)", r.returncode == 0, r.stderr)
    itxt = open(ipfs_p).read()
    isv = yaml.safe_load(itxt)["services"]
    check("compose-ipfs: exactly one service 'ipfs'", list(isv) == ["ipfs"])
    sv = isv["ipfs"]
    check("compose-ipfs: image ipfs/kubo pinned through KUBO_VERSION (no latest)",
          sv["image"].startswith("ipfs/kubo:${KUBO_VERSION") and "latest" not in itxt.replace("no latest", ""), sv["image"])
    r = run(["docker", "compose", "--env-file", os.path.join(NET, "versions.env"), "-f", ipfs_p, "config", "--images"])
    check("compose-ipfs: resolved image is ipfs/kubo:" + env.get("KUBO_VERSION", "?"),
          r.stdout.strip() == "ipfs/kubo:" + env.get("KUBO_VERSION", "?") + "@" + env.get("KUBO_DIGEST", "?"), r.stdout + r.stderr)
    check("compose-ipfs: RPC API published on 127.0.0.1:5001 only, no other port", sv.get("ports") == ["127.0.0.1:5001:5001"], str(sv.get("ports")))
    check("compose-ipfs: not on the pcbd network (unauthenticated RPC)", "pcbd" not in (sv.get("networks") or []) and "pcbd" not in (sv.get("networks") or {}))
    check("compose-ipfs: own network, not external", yaml.safe_load(itxt)["networks"]["ipfs"].get("external") is None)
    check("compose-ipfs: runs --offline (no DHT/swarm)", "ipfs daemon --offline" in itxt)
    check("compose-ipfs: gateway stays on loopback", "Addresses.Gateway /ip4/127.0.0.1/" in itxt)
    check("compose-ipfs: restart, mem_limit, no-new-privileges, cap_drop ALL",
          sv.get("restart") == "unless-stopped" and "mem_limit" in sv and "no-new-privileges:true" in sv.get("security_opt", [])
          and sv.get("cap_drop") == ["ALL"])
    check("compose-ipfs: data in named volume ipfs-data", sv.get("volumes") == ["ipfs-data:/data/ipfs"])
    t = sv["healthcheck"]["test"]
    check("compose-ipfs healthcheck: ipfs id against the local API (image has no wget/nc)",
          t == ["CMD", "ipfs", "--api", "/ip4/127.0.0.1/tcp/5001", "id"], str(t))
    check("compose-ipfs: no credentials", not re.search(r"password|secret|swarm\.key", itxt, re.I))
check("versions.env KUBO_VERSION is an exact v-prefixed tag", re.fullmatch(r"v\d+\.\d+\.\d+", env.get("KUBO_VERSION", "")) is not None)
check("network.sh up starts compose-ipfs.yaml and waits for health", re.search(r"compose compose-ipfs\.yaml up -d --wait", nsh_txt) is not None)
check("network.sh down covers compose-ipfs.yaml via the compose-*.yaml glob", "compose-*.yaml" in nsh_txt)
check("README has an IPFS section", "## IPFS (Kubo, Phase 5)" in open(os.path.join(NET, "README.md")).read())
check(".gitignore covers opening-shares/ (opening-key shares) and .pcbd/", "opening-shares/" in gi and ".pcbd/" in gi)
check("no opening-key share or public.json tracked",
      not any(re.search(r"(^|/)(share-[^/]*\.json|public\.json)$", t) for t in run(["git", "ls-files"], cwd=ROOT).stdout.split()))
demo = os.path.join(ROOT, "scripts", "demo.sh")
r = run(["bash", "-n", demo])
check("bash -n scripts/demo.sh", r.returncode == 0, r.stderr)
dtxt = open(demo).read()
check("demo.sh uses the Phase 5 commands (keygen, tender doc, bid seal/submit, opening partial/reveal)",
      all(x in dtxt for x in ["opening keygen", "tender doc", "bid seal", "bid submit", "opening partial", "opening reveal"]))
check("demo.sh runs the dealer as a neutral org, not the PE", re.search(r"pc (bppa/registrar1|cag/auditor1) opening keygen", dtxt) is not None
      and "lged/pe1 opening keygen" not in dtxt)
check("demo.sh sets up the opening key (3-of-5 per D1: any --threshold given must be 3) and uses --doc-cid",
      "opening keygen" in dtxt and "--doc-cid" in dtxt
      and all(v == "3" for v in re.findall(r"--threshold[ =](\S+)", dtxt)))
check("demo.sh registers the opening key and has the negative steps",
      "opening register --tender DEMO-A" in dtxt and "no opening key is registered" in dtxt
      and "differs from the opening key registered on chain" in dtxt)
check("demo.sh keeps set -euo pipefail", "set -euo pipefail" in dtxt)
check(".gitignore covers .pcbd-oracle/ (oracle key, TLS certificate, attestation log)", ".pcbd-oracle/" in gi)
check("demo.sh runs the oracle simulators on loopback and uses them for R4, R14 and R16",
      "pcbd-oracle" in dtxt and "127.0.0.1:8091" in dtxt and "127.0.0.1:8092" in dtxt and "/guarantees" in dtxt
      and "/performance-securities" in dtxt and "--perf-endorsers" in dtxt
      and "inv bb/bank1" not in dtxt and "inv finance/ibas1" not in dtxt)
check("demo.sh secures the oracles with mutual TLS and audits the attestations",
      "--client-ca" in dtxt and "--allow-client" in dtxt and "--cert " in dtxt and "verify-attestation --kind guarantee" in dtxt
      and "verify-attestation --kind performance" in dtxt and "verify-attestation --kind payment" in dtxt and "tampered" in dtxt)
check("demo.sh runs the conflict-of-interest check", " coi --tender DEMO-A" in dtxt and "CONFLICT lged/tec1 spouse-owner B003" in dtxt)

print(f"\n{passed} passed, {len(failures)} failed")
sys.exit(1 if failures else 0)
