// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Command brokercheck maintains the broker lists in data/. It emails nobody.
//
//	go run ./scripts/brokercheck validate [file]
//	go run ./scripts/brokercheck audit [--file data/brokers.yaml] [--timeout 10] [--fix] [--fail-on-dead]
//
// validate reports structural problems: a truncated entry count, missing id or
// name, duplicate ids, unknown regions, implausible email addresses and
// malformed URLs. With no file it checks both lists in data/.
//
// audit looks up each broker's mail domain and website. --fix blanks the
// address of every broker whose mail domain is dead and appends a dated note.
// Website results are never acted on: many privacy pages refuse automated
// requests, so they say nothing certain about the broker.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/justinjdev/outis/data"
	"github.com/justinjdev/outis/internal/broker"
)

const usage = "usage: brokercheck validate [file] | brokercheck audit [--file path] [--timeout seconds] [--fix] [--fail-on-dead]"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch args[0] {
	case "validate":
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 1 {
			return errors.New(usage)
		}
		return validate(fs.Arg(0))
	case "audit":
		file := fs.String("file", "data/brokers.yaml", "broker list to check")
		timeout := fs.Int("timeout", 10, "seconds per check")
		fix := fs.Bool("fix", false, "blank the address of every broker with a dead mail domain")
		failOnDead := fs.Bool("fail-on-dead", false, "exit non-zero if any mail domain is dead")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return errors.New(usage)
		}
		return audit(*file, time.Duration(*timeout)*time.Second, *failOnDead, *fix)
	}
	return errors.New(usage)
}

// validate checks the file at path, or with no path both lists in data/. A
// given file gets the lower floor: it is often a partial batch of candidates.
func validate(path string) error {
	if path == "" {
		if err := validateOne("data/brokers.yaml", data.BrokersYAML, broker.MinSaneBrokerCount); err != nil {
			return err
		}
		return validateOne("data/brokers-verified.yaml", data.BrokersVerifiedYAML, broker.MinVerifiedBrokerCount)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return validateOne(path, raw, broker.MinVerifiedBrokerCount)
}

func validateOne(where string, raw []byte, minCount int) error {
	db, err := broker.Validate(raw, minCount)
	if err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	fmt.Printf("%s is valid (%d brokers)\n", where, len(db.Brokers))
	return nil
}
