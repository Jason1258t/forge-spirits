package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"forge.local/taskpg"
	"forge.local/worker/delivery"
	"forge.local/worker/strictjson"
	"forge.local/worker/tasksqlite"
	"io"
	"os"
)

func feature(ctx context.Context, flags *flag.FlagSet, args []string, out, diagnostic io.Writer) int {
	var target delivery.FeatureTarget
	flags.StringVar(&target.Feature, "feature", "", "Feature ID")
	flags.StringVar(&target.Tip, "tip", "", "Approved full commit ID")
	flags.StringVar(&target.Worker, "worker", "", "Bound project worker")
	flags.StringVar(&target.Environment, "environment", "", "Environment ID")
	flags.StringVar(&target.Directory, "target", "", "Existing private directory")
	profile := flags.String("profile", "", "Trusted chain profile")
	state := flags.String("state", "", "Chain journal directory")
	sqlite := flags.String("sqlite", "", "Existing local task file")
	pg := flags.String("postgres-env", "", "Worker DSN variable name")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || (*sqlite == "") == (*pg == "") {
		return 2
	}
	var p delivery.Profile
	if strictjson.Read(*profile, &p) != nil {
		return 2
	}
	gate, err := delivery.NewGate(*state, p)
	if err != nil {
		return 2
	}
	var db delivery.Authority
	if *sqlite != "" {
		info, err := os.Lstat(*sqlite)
		if err != nil || !info.Mode().IsRegular() {
			return 2
		}
		store, err := tasksqlite.Open(*sqlite)
		if err != nil {
			return 1
		}
		defer store.Close()
		db = store.ForWorker(target.Worker)
	} else {
		store, err := taskpg.Open(ctx, os.Getenv(*pg))
		if err != nil {
			return 1
		}
		defer store.Close()
		db = store.ForWorker(target.Worker)
	}
	results, err := gate.PublishFeature(ctx, db, target)
	if json.NewEncoder(out).Encode(results) != nil {
		return 1
	}
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 1
	}
	return 0
}
