package main

import (
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
)

type ccInfo struct {
	Name, Version, Label string
	Sequence             int
}

// deployment is one entry of deploy/history.json (newest first), written by .cd/deploy.sh.
type deployment struct {
	SHA, Environment, Result string
	Images                   map[string]string
	Chaincode                ccInfo
	DeployedAt               int64
	CDRunURL, ChecksURL      string
	RolledBack               []string
}

var (
	ordererPorts = []string{"7050", "8050", "9050", "10050", "11050", "12050", "13050"} // loopback ports of the seven orderers
	peerOrgs     = []string{"bppa", "bcc", "cag", "acc", "civil", "lged"}
)

const healthTTL = 5 * time.Second

// netHealth is the real healthProbe: TCP reachability of the orderers and the block height of each peer (qscc).
type netHealth struct {
	gw      gateway
	channel string

	mu      sync.Mutex
	at      time.Time
	up      int
	heights []peerHeight
}

func (n *netHealth) refresh(force bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !force && !n.at.IsZero() && time.Since(n.at) < healthTTL {
		return
	}
	var wg sync.WaitGroup
	ups := make([]bool, len(ordererPorts))
	for i, port := range ordererPorts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second); err == nil {
				_ = c.Close()
				ups[i] = true
			}
		}()
	}
	hs := make([]peerHeight, len(peerOrgs))
	for i, org := range peerOrgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hs[i] = peerHeight{Org: org}
			ev, err := n.gw.Admin(org)
			if err != nil {
				return
			}
			raw, err := ev.Evaluate("GetChainInfo", n.channel)
			if err != nil {
				return
			}
			var info common.BlockchainInfo
			if proto.Unmarshal(raw, &info) == nil {
				hs[i].Height, hs[i].OK = info.Height, true
			}
		}()
	}
	wg.Wait()
	n.up = 0
	for _, u := range ups {
		if u {
			n.up++
		}
	}
	n.heights, n.at = hs, time.Now()
}

func (n *netHealth) orderersUp() (int, int) {
	n.refresh(false)
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.up, len(ordererPorts)
}

func (n *netHealth) peerHeights(fresh bool) []peerHeight {
	n.refresh(fresh)
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]peerHeight(nil), n.heights...)
}

type systemData struct {
	Version           string
	Current, Previous *deployment
	OrderersUp, Total int
	HaveHealth        bool
	Peers             []peerHeight
	InSync            bool
}

func safeLink(u string) bool { return strings.HasPrefix(u, "https://") }

func (p *portal) systemPage(w http.ResponseWriter, r *http.Request) {
	d := systemData{Version: os.Getenv("PCBD_VERSION")}
	if d.Version == "" {
		d.Version = "development build"
	}
	var hist []deployment
	if err := p.st.readJSON("deploy/history.json", &hist); err == nil {
		for i := range hist {
			if !safeLink(hist[i].CDRunURL) {
				hist[i].CDRunURL = ""
			}
			if !safeLink(hist[i].ChecksURL) {
				hist[i].ChecksURL = ""
			}
		}
		if len(hist) > 0 {
			d.Current = &hist[0]
		}
		if len(hist) > 1 {
			d.Previous = &hist[1]
		}
	}
	if p.health != nil {
		d.HaveHealth = true
		d.OrderersUp, d.Total = p.health.orderersUp()
		d.Peers = p.health.peerHeights(false)
		var lo, hi uint64
		first := true
		for _, h := range d.Peers {
			if !h.OK {
				continue
			}
			if first || h.Height < lo {
				lo = h.Height
			}
			if first || h.Height > hi {
				hi = h.Height
			}
			first = false
		}
		d.InSync = !first && hi-lo <= 1
	}
	p.render(w, r, http.StatusOK, "system", page{Title: "System status", User: p.optUser(r), Data: d})
}
