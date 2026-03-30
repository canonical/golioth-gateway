package snapdclient

import (
	"bufio"
	"bytes"
	"strings"
)

// parseAssertionStream parses a stream of snap assertions (text format)
// separated by double newlines. Each assertion's key-value headers are
// extracted into an Assertion.
func parseAssertionStream(data []byte) []Assertion {
	// Assertions in the stream are separated by double newlines.
	// Each assertion has headers (key: value), then a blank line,
	// then an optional body, then a blank line, then a signature block.
	// We only care about the headers.
	var assertions []Assertion

	sections := bytes.SplitSeq(data, []byte("\n\n"))
	for section := range sections {
		section = bytes.TrimSpace(section)
		if len(section) == 0 {
			continue
		}

		headers := make(map[string]string)
		scanner := bufio.NewScanner(bytes.NewReader(section))
		for scanner.Scan() {
			line := scanner.Text()
			// Stop at blank lines or signature blocks.
			if line == "" {
				break
			}
			// Skip non-header lines (e.g., signature lines starting with space or non-ascii).
			if !strings.Contains(line, ": ") {
				break
			}
			parts := strings.SplitN(line, ": ", 2)
			if len(parts) == 2 {
				headers[parts[0]] = parts[1]
			}
		}

		if len(headers) > 0 {
			assertions = append(assertions, Assertion{Headers: headers})
		}
	}

	return assertions
}
