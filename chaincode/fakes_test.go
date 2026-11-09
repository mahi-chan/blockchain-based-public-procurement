package main

import (
	"crypto/x509"
	"sort"
	"strings"

	"github.com/hyperledger/fabric-chaincode-go/v2/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-protos-go-apiv2/ledger/queryresult"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// fakeStub is an in-memory ChaincodeStubInterface; unimplemented methods panic (nil embed).
type fakeStub struct {
	shim.ChaincodeStubInterface
	state     map[string][]byte // committed state: reads (incl. range queries) see only this
	pending   map[string][]byte // this tx's writes; nil value = delete; applied by commit()
	ts        int64
	txid      string
	eventName string
	eventData []byte
	events    int // SetEvent calls in the current tx
	valParams map[string][]byte
	valErr    error    // injected SetStateValidationParameter failure
	ranges    []string // object types of range queries (GetStateByPartialCompositeKey), oldest first
}

func newFakeStub() *fakeStub {
	return &fakeStub{state: map[string][]byte{}, pending: map[string][]byte{}, valParams: map[string][]byte{}, txid: "tx"}
}

func (f *fakeStub) GetState(k string) ([]byte, error) {
	v, ok := f.state[k]
	if !ok {
		return nil, nil
	}
	return append([]byte(nil), v...), nil
}
func (f *fakeStub) PutState(k string, v []byte) error {
	f.pending[k] = append([]byte{}, v...)
	return nil
}
func (f *fakeStub) DelState(k string) error { f.pending[k] = nil; return nil }

// commit applies the tx's writes (successful tx); discard drops them (failed tx).
func (f *fakeStub) commit() {
	for k, v := range f.pending {
		if v == nil {
			delete(f.state, k)
		} else {
			f.state[k] = v
		}
	}
	f.pending = map[string][]byte{}
}
func (f *fakeStub) discard() { f.pending = map[string][]byte{} }
func (f *fakeStub) CreateCompositeKey(t string, a []string) (string, error) {
	return shim.CreateCompositeKey(t, a)
}
func (f *fakeStub) SplitCompositeKey(k string) (string, []string, error) {
	return (&shim.ChaincodeStub{}).SplitCompositeKey(k)
}
func (f *fakeStub) GetTxTimestamp() (*timestamppb.Timestamp, error) {
	return &timestamppb.Timestamp{Seconds: f.ts}, nil
}
func (f *fakeStub) GetTxID() string { return f.txid }
func (f *fakeStub) SetEvent(name string, payload []byte) error {
	f.eventName, f.eventData = name, payload
	f.events++
	return nil
}
func (f *fakeStub) SetStateValidationParameter(k string, ep []byte) error {
	if f.valErr != nil {
		return f.valErr
	}
	f.valParams[k] = ep
	return nil
}
func (f *fakeStub) GetStateByPartialCompositeKey(t string, a []string) (shim.StateQueryIteratorInterface, error) {
	f.ranges = append(f.ranges, t)
	prefix, err := shim.CreateCompositeKey(t, a)
	if err != nil {
		return nil, err
	}
	var keys []string
	for k := range f.state {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	it := &fakeIter{}
	for _, k := range keys {
		it.kvs = append(it.kvs, &queryresult.KV{Key: k, Value: f.state[k]})
	}
	return it, nil
}

type fakeIter struct {
	kvs []*queryresult.KV
	pos int
}

func (i *fakeIter) HasNext() bool { return i.pos < len(i.kvs) }
func (i *fakeIter) Close() error  { return nil }
func (i *fakeIter) Next() (*queryresult.KV, error) {
	kv := i.kvs[i.pos]
	i.pos++
	return kv, nil
}

// fakeID implements the parts of cid.ClientIdentity the chaincode uses.
type fakeID struct {
	cid.ClientIdentity
	id, msp string
	attrs   map[string]string
	certRaw string // stands in for the DER of the caller certificate (its SHA-256 is the fingerprint)
}

func (f *fakeID) GetX509Certificate() (*x509.Certificate, error) {
	return &x509.Certificate{Raw: []byte(f.certRaw)}, nil
}

func (f *fakeID) GetID() (string, error)    { return f.id, nil }
func (f *fakeID) GetMSPID() (string, error) { return f.msp, nil }
func (f *fakeID) GetAttributeValue(n string) (string, bool, error) {
	v, ok := f.attrs[n]
	return v, ok, nil
}

type fakeCtx struct {
	stub *fakeStub
	id   *fakeID
}

func (c *fakeCtx) GetStub() shim.ChaincodeStubInterface  { return c.stub }
func (c *fakeCtx) GetClientIdentity() cid.ClientIdentity { return c.id }
