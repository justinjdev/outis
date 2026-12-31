// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package history

// Details is how much of the profile a letter carried. The numbers are stored
// in removal_requests.minimal, which started as a yes or no.
type Details int

const (
	DetailsFull    Details = 0
	DetailsMinimal Details = 1 // name, email and country (options.minimal_details)
	DetailsArea    Details = 2 // name, every email address, city, state, ZIP and country
)
