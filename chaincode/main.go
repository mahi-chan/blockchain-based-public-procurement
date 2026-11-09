package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"os"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

// serverFromEnv returns a chaincode-as-a-service server when CHAINCODE_SERVER_ADDRESS is set,
// otherwise nil (the chaincode is then started the classic way, launched by the peer).
//
// Environment:
//
//	CHAINCODE_SERVER_ADDRESS   listen address, e.g. 0.0.0.0:9999
//	CHAINCODE_ID               package ID reported by `peer lifecycle chaincode install`
//	CHAINCODE_TLS_DISABLED     "true" turns TLS off (local development only); anything else keeps TLS on
//	CHAINCODE_TLS_KEY_FILE     PEM private key of the chaincode server   (TLS on)
//	CHAINCODE_TLS_CERT_FILE    PEM certificate of the chaincode server   (TLS on)
//	CHAINCODE_CLIENT_CA_FILE   PEM CA that signed the peer's client cert (TLS on; mutual TLS)
func serverFromEnv(getenv func(string) string, cc shim.Chaincode) (*shim.ChaincodeServer, error) {
	addr := getenv("CHAINCODE_SERVER_ADDRESS")
	if addr == "" {
		return nil, nil
	}
	ccid := getenv("CHAINCODE_ID")
	if ccid == "" {
		return nil, fmt.Errorf("CHAINCODE_ID must be set when CHAINCODE_SERVER_ADDRESS is set")
	}
	s := &shim.ChaincodeServer{CCID: ccid, Address: addr, CC: cc}
	if getenv("CHAINCODE_TLS_DISABLED") == "true" {
		s.TLSProps.Disabled = true
		return s, nil
	}
	keyFile, certFile, caFile := getenv("CHAINCODE_TLS_KEY_FILE"), getenv("CHAINCODE_TLS_CERT_FILE"), getenv("CHAINCODE_CLIENT_CA_FILE")
	var err error
	if s.TLSProps.Key, err = readEnvFile(getenv, "CHAINCODE_TLS_KEY_FILE"); err != nil {
		return nil, err
	}
	if s.TLSProps.Cert, err = readEnvFile(getenv, "CHAINCODE_TLS_CERT_FILE"); err != nil {
		return nil, err
	}
	if s.TLSProps.ClientCACerts, err = readEnvFile(getenv, "CHAINCODE_CLIENT_CA_FILE"); err != nil {
		return nil, err
	}
	// Fail at startup, naming the file, rather than at the first peer connection.
	if _, err := tls.X509KeyPair(s.TLSProps.Cert, s.TLSProps.Key); err != nil {
		return nil, fmt.Errorf("%s / %s: not a matching PEM certificate and key: %w", certFile, keyFile, err)
	}
	if !x509.NewCertPool().AppendCertsFromPEM(s.TLSProps.ClientCACerts) {
		return nil, fmt.Errorf("%s: no PEM certificate found", caFile)
	}
	return s, nil
}

func readEnvFile(getenv func(string) string, name string) ([]byte, error) {
	path := getenv(name)
	if path == "" {
		return nil, fmt.Errorf("%s must be set (or CHAINCODE_TLS_DISABLED=true for local development)", name)
	}
	b, err := os.ReadFile(path) // #nosec G304 -- TLS file path from the deployer-set CHAINCODE_TLS_* env vars, not from transactions
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return b, nil
}

// checkBuild refuses to start a demotime (1 day = 5 s) or showcasetime (1 day = 20 s) build unless the operator
// opted in with PCBD_ALLOW_DEMOTIME=1 / PCBD_ALLOW_SHOWCASETIME=1, so a demo image can never be deployed to production by accident.
func checkBuild(getenv func(string) string) error {
	if demoBuild && getenv("PCBD_ALLOW_DEMOTIME") != "1" {
		return fmt.Errorf("this is a demotime build (1 rule day = 5 s, shortened deadlines) and must not run on a real network: set PCBD_ALLOW_DEMOTIME=1 to run the demo, or deploy the production image")
	}
	if showcaseBuild && getenv("PCBD_ALLOW_SHOWCASETIME") != "1" {
		return fmt.Errorf("this is a showcasetime build (1 rule day = 20 s, shortened deadlines) and must not run on a real network: set PCBD_ALLOW_SHOWCASETIME=1 to run the showcase, or deploy the production image")
	}
	return nil
}

// run builds the chaincode and serves it either as a CCaaS server or the classic way.
func run(getenv func(string) string) error {
	if err := checkBuild(getenv); err != nil {
		return err
	}
	cc, err := contractapi.NewChaincode(&ProcureContract{})
	if err != nil {
		return fmt.Errorf("error creating ProcureChain-BD chaincode: %w", err)
	}
	server, err := serverFromEnv(getenv, cc)
	if err != nil {
		return fmt.Errorf("invalid chaincode server configuration: %w", err)
	}
	if server != nil {
		return server.Start()
	}
	return cc.Start()
}

func main() {
	if err := run(os.Getenv); err != nil {
		log.Panicf("ProcureChain-BD chaincode: %v", err)
	}
}
