package main

import (
	"log"

	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
)

func main() {
	cc, err := contractapi.NewChaincode(&ProcureContract{})
	if err != nil {
		log.Panicf("error creating ProcureChain-BD chaincode: %v", err)
	}
	if err := cc.Start(); err != nil {
		log.Panicf("error starting ProcureChain-BD chaincode: %v", err)
	}
}
