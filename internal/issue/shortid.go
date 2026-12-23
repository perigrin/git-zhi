// ABOUTME: The short display form of an issue ID: the last 8 hex digits, which
// ABOUTME: are random in a UUIDv7, so issues created together stay distinguishable.
package issue

import "github.com/gofrs/uuid/v5"

// ShortIDLen is the number of hex digits in a short ID.
const ShortIDLen = 8

// ShortID returns the display form of id. A UUIDv7's leading digits are its
// millisecond timestamp, and the first 8 change only every 65.5 seconds, so a
// prefix names every issue created in that window (#37). The trailing digits
// are random.
func ShortID(id uuid.UUID) string {
	return Short(id.String())
}

// Short returns the display form of an ID already held as a string: the last 8
// characters of a canonical 36-character UUID, otherwise up to the first 8.
func Short(id string) string {
	if len(id) == 36 {
		return id[36-ShortIDLen:]
	}
	if len(id) > ShortIDLen {
		return id[:ShortIDLen]
	}
	return id
}
