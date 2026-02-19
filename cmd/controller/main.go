package main

import (
	"flag"
	"log"
	"net/http"

	"github.com/130e/cmdcenter/internal/controller"
	"github.com/130e/cmdcenter/internal/rules"
)

func main() {
	rulePath := flag.String("rule", "rules/demo.yaml", "rule file path")
	addr := flag.String("listen", ":8443", "listen address")
	flag.Parse()

	rule, err := rules.Load(*rulePath)
	if err != nil {
		log.Fatalf("load rule: %v", err)
	}

	srv := controller.New(rule)
	mux := http.NewServeMux()
	srv.Routes(mux)

	log.Printf("controller listening on %s for run %q", *addr, rule.Name)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
