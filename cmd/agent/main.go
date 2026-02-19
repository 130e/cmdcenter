package main

import (
	"flag"
	"log"

	"github.com/130e/cmdcenter/internal/agent"
)

func main() {
	id := flag.String("id", "", "agent id")
	central := flag.String("central", "http://127.0.0.1:8443", "controller address")
	runName := flag.String("run_name", "", "run name")
	token := flag.String("token", "", "agent token")
	autoInit := flag.Bool("init", false, "send init event after register")
	oneShot := flag.Bool("1", false, "exit after observing session terminal")
	payload := flag.String("payload", "", "comma-separated key=value pairs used as init vars")
	flag.Parse()

	if *id == "" || *runName == "" || *token == "" {
		log.Fatal("-id, -run_name and -token are required")
	}

	r := agent.New(*id, *runName, *token, *central, *oneShot, *autoInit, agent.ParsePayloadArg(*payload))
	if err := r.Start(); err != nil {
		log.Fatal(err)
	}
}
