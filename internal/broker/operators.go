// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package broker

import (
	"slices"
	"sync"

	"github.com/drumandbytes/delistd/data"
)

// OperatorIDs are the companies that run the large US people-search sites and
// take requests by email. One letter to each names its other sites
// (also_covers); docs/findings-forms.md says where the grouping comes from.
var OperatorIDs = []string{
	"mississippi-tornado-alley-llc", "truepeoplesearch", "family-tree-now-llc", "intelius", "beenverified",
	"infopay", "truthfinder", "instantcheckmate", "truth-now", "whitepages", "peoplefinders-llc",
}

var parseBuiltIn = sync.OnceValues(func() (*BrokerDatabase, error) { return Parse(data.BrokersYAML) })

// BuiltIn is the list inside the binary, minus the addresses that bounced for
// this user. The operator letters use it because a downloaded list lacks
// also_covers.
func BuiltIn() (*BrokerDatabase, error) {
	parsed, err := parseBuiltIn()
	if err != nil {
		return nil, err
	}
	dead, err := LoadDeadEmails()
	if err != nil {
		return nil, err
	}
	db := *parsed
	db.Brokers = slices.Clone(parsed.Brokers)
	db.clearDead(dead)
	return &db, nil
}
