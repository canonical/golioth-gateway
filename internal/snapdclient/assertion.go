package snapdclient

import (
	"bufio"
	"bytes"
	"strings"
)

// parseHeaders extracts key-value headers from a single assertion section.
func parseHeaders(section []byte) map[string]string {
	headers := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(section))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || !strings.Contains(line, ": ") {
			break
		}
		parts := strings.SplitN(line, ": ", 2)
		if len(parts) == 2 {
			headers[parts[0]] = parts[1]
		}
	}
	return headers
}

// parseAssertionStream parses a stream of snap assertions (text format)
// separated by double newlines. Each assertion's key-value headers are
// extracted into an Assertion.
func parseAssertionStream(data []byte) []Assertion {
	var assertions []Assertion

	sections := bytes.SplitSeq(data, []byte("\n\n"))
	for section := range sections {
		section = bytes.TrimSpace(section)
		if len(section) == 0 {
			continue
		}

		if headers := parseHeaders(section); len(headers) > 0 {
			assertions = append(assertions, Assertion{Headers: headers})
		}
	}

	return assertions
}
