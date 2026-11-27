package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxJSONDepth = 32

// Decode validates the raw JSON shape before decoding the public DTO. It
// rejects duplicate keys, missing properties, unknown properties, malformed
// fixed-length tuples, and trailing JSON values.
func Decode(data []byte) (Report, error) {
	var zero Report
	if !utf8.Valid(data) {
		return zero, errors.New("report JSON is not valid UTF-8")
	}
	if !validEscapedSurrogates(data) {
		return zero, errors.New("report JSON contains an unpaired Unicode surrogate")
	}

	rawDecoder := json.NewDecoder(bytes.NewReader(data))
	rawDecoder.UseNumber()
	raw, err := parseJSONValue(rawDecoder, 0)
	if err != nil {
		return zero, fmt.Errorf("parse report JSON: %w", err)
	}
	if _, ok := raw.(map[string]any); !ok {
		return zero, errors.New("report JSON must be an object")
	}
	if _, err := rawDecoder.Token(); err != io.EOF {
		if err == nil {
			return zero, errors.New("report JSON contains a trailing value")
		}
		return zero, fmt.Errorf("read after report JSON: %w", err)
	}
	if err := validateRawShape(raw); err != nil {
		return zero, err
	}

	canonical, err := json.Marshal(raw)
	if err != nil {
		return zero, fmt.Errorf("canonicalize report integers: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(canonical))
	decoder.DisallowUnknownFields()
	var report Report
	if err := decoder.Decode(&report); err != nil {
		return zero, fmt.Errorf("decode report DTO: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return zero, errors.New("report JSON contains a trailing DTO value")
		}
		return zero, fmt.Errorf("read after report DTO: %w", err)
	}
	if err := report.Validate(); err != nil {
		return zero, err
	}
	return report, nil
}

// Marshal validates a DTO before emitting its schema-defined JSON form.
func Marshal(report Report) ([]byte, error) {
	if err := report.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(report)
}

func parseJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > maxJSONDepth {
		return nil, errors.New("report JSON exceeds the supported nesting depth")
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch value := token.(type) {
	case json.Delim:
		switch value {
		case '{':
			object := make(map[string]any)
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, errors.New("report object has a non-string property name")
				}
				if _, exists := object[key]; exists {
					return nil, fmt.Errorf("report JSON contains duplicate property %q", key)
				}
				child, err := parseJSONValue(decoder, depth+1)
				if err != nil {
					return nil, err
				}
				object[key] = child
			}
			closing, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			if closing != json.Delim('}') {
				return nil, errors.New("report JSON object is not closed")
			}
			return object, nil
		case '[':
			array := make([]any, 0)
			for decoder.More() {
				child, err := parseJSONValue(decoder, depth+1)
				if err != nil {
					return nil, err
				}
				array = append(array, child)
			}
			closing, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			if closing != json.Delim(']') {
				return nil, errors.New("report JSON array is not closed")
			}
			return array, nil
		default:
			return nil, errors.New("unexpected JSON delimiter")
		}
	case json.Number, string, bool, nil:
		return value, nil
	default:
		return nil, fmt.Errorf("unexpected JSON token type %T", token)
	}
}

func validEscapedSurrogates(data []byte) bool {
	for i := 0; i < len(data); {
		if data[i] != '"' {
			i++
			continue
		}
		i++
		for i < len(data) {
			switch data[i] {
			case '"':
				i++
				goto nextString
			case '\\':
				i++
				if i >= len(data) {
					return false
				}
				if data[i] != 'u' {
					i++
					continue
				}
				code, ok := unicodeEscapeValue(data, i+1)
				if !ok {
					return false
				}
				i += 5
				if code >= 0xd800 && code <= 0xdbff {
					if i+5 >= len(data) || data[i] != '\\' || data[i+1] != 'u' {
						return false
					}
					low, ok := unicodeEscapeValue(data, i+2)
					if !ok || low < 0xdc00 || low > 0xdfff {
						return false
					}
					i += 6
				} else if code >= 0xdc00 && code <= 0xdfff {
					return false
				}
			default:
				i++
			}
		}
		return false
	nextString:
	}
	return true
}

func unicodeEscapeValue(data []byte, start int) (uint16, bool) {
	if start+4 > len(data) {
		return 0, false
	}
	value := uint16(0)
	for _, digit := range data[start : start+4] {
		value <<= 4
		switch {
		case digit >= '0' && digit <= '9':
			value |= uint16(digit - '0')
		case digit >= 'a' && digit <= 'f':
			value |= uint16(digit-'a') + 10
		case digit >= 'A' && digit <= 'F':
			value |= uint16(digit-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func validateRawShape(value any) error {
	root, err := exactObject(value, "$", "schema_version", "tool_version", "repository", "pull_request", "source_url", "pr_state", "head_sha", "capture_started_at", "capture_finished_at", "coverage", "records", "rechecked_head_sha")
	if err != nil {
		return err
	}
	for _, key := range []string{"schema_version", "tool_version", "repository", "source_url", "pr_state", "head_sha", "capture_started_at", "capture_finished_at"} {
		if err := requiredString(root, key, "$"+"."+key); err != nil {
			return err
		}
	}
	if err := nullableString(root["rechecked_head_sha"], "$.rechecked_head_sha"); err != nil {
		return err
	}
	if err := integerProperty(root, "pull_request", "$.pull_request", 1, math.MaxInt32, false); err != nil {
		return err
	}

	global, err := exactObject(root["coverage"], "$.coverage", "report_status", "rest_comments", "thread_enumeration", "head_consistency", "thread_state_atomic", "observed_thread_count", "observed_root_count", "observed_record_count", "selected_record_count", "omitted_record_count", "unresolved_filter", "reasons", "warnings")
	if err != nil {
		return err
	}
	for _, key := range []string{"report_status", "rest_comments", "thread_enumeration", "head_consistency"} {
		if err := requiredString(global, key, "$.coverage."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"thread_state_atomic", "unresolved_filter"} {
		if err := requiredBool(global, key, "$.coverage."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"observed_thread_count", "observed_root_count", "observed_record_count", "selected_record_count", "omitted_record_count"} {
		if err := integerProperty(global, key, "$.coverage."+key, 0, math.MaxInt64, false); err != nil {
			return err
		}
	}
	if err := stringArray(global["reasons"], "$.coverage.reasons"); err != nil {
		return err
	}
	if err := stringArray(global["warnings"], "$.coverage.warnings"); err != nil {
		return err
	}

	records, err := requiredArray(root, "records", "$.records")
	if err != nil {
		return err
	}
	for index, item := range records {
		if err := validateRawRecord(item, fmt.Sprintf("$.records[%d]", index)); err != nil {
			return err
		}
	}
	return nil
}

func validateRawRecord(value any, path string) error {
	object, err := exactObject(value, path, "record_id", "thread_id", "comment_id", "comment_node_id", "source_url", "anchor", "platform_state", "coverage", "evidence", "provenance", "semantic_verification", "requires_human_review")
	if err != nil {
		return err
	}
	for _, key := range []string{"record_id", "source_url", "semantic_verification"} {
		if err := requiredString(object, key, path+"."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"thread_id", "comment_id", "comment_node_id"} {
		if err := nullableString(object[key], path+"."+key); err != nil {
			return err
		}
	}
	if err := requiredBool(object, "requires_human_review", path+".requires_human_review"); err != nil {
		return err
	}

	anchor, err := exactObject(object["anchor"], path+".anchor", "path", "side", "start_side", "subject", "start", "end", "original_commit_sha", "comment_commit_sha")
	if err != nil {
		return err
	}
	for _, key := range []string{"path", "side", "start_side", "subject", "original_commit_sha", "comment_commit_sha"} {
		if err := nullableString(anchor[key], path+".anchor."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"start", "end"} {
		if err := integerProperty(anchor, key, path+".anchor."+key, 1, math.MaxInt64, true); err != nil {
			return err
		}
	}

	platform, err := exactObject(object["platform_state"], path+".platform_state", "resolved", "outdated", "author_reply_observed")
	if err != nil {
		return err
	}
	for _, key := range []string{"resolved", "outdated", "author_reply_observed"} {
		if err := nullableBool(platform[key], path+".platform_state."+key); err != nil {
			return err
		}
	}

	coverage, err := exactObject(object["coverage"], path+".coverage", "reply_enumeration", "range_evidence", "reasons")
	if err != nil {
		return err
	}
	for _, key := range []string{"reply_enumeration", "range_evidence"} {
		if err := requiredString(coverage, key, path+".coverage."+key); err != nil {
			return err
		}
	}
	if err := stringArray(coverage["reasons"], path+".coverage.reasons"); err != nil {
		return err
	}

	evidence, err := exactObject(object["evidence"], path+".evidence", "classification", "file_changed", "direct_overlap", "nearest_changed_old_line_distance", "nearest_changed_old_lines", "changed_old_ranges", "insertion_boundaries", "adjacent_insertion", "patch_verification")
	if err != nil {
		return err
	}
	for _, key := range []string{"classification", "patch_verification"} {
		if err := requiredString(evidence, key, path+".evidence."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"file_changed", "direct_overlap", "adjacent_insertion"} {
		if err := nullableBool(evidence[key], path+".evidence."+key); err != nil {
			return err
		}
	}
	if err := integerProperty(evidence, "nearest_changed_old_line_distance", path+".evidence.nearest_changed_old_line_distance", 0, math.MaxInt64, true); err != nil {
		return err
	}
	for _, key := range []string{"nearest_changed_old_lines", "changed_old_ranges"} {
		if err := nullableIntervals(evidence[key], path+".evidence."+key); err != nil {
			return err
		}
	}
	if err := nullableIntegerArray(evidence["insertion_boundaries"], path+".evidence.insertion_boundaries", 0); err != nil {
		return err
	}

	provenance, err := exactObject(object["provenance"], path+".provenance", "provider", "algorithm_version", "comparison_type", "rest_api_version", "relation", "compare_file_list_coverage", "old_blob", "head_blob", "head_sha", "observed_at", "sources")
	if err != nil {
		return err
	}
	for _, key := range []string{"provider", "algorithm_version", "comparison_type", "rest_api_version", "relation", "compare_file_list_coverage", "head_sha", "observed_at"} {
		if err := requiredString(provenance, key, path+".provenance."+key); err != nil {
			return err
		}
	}
	for _, key := range []string{"old_blob", "head_blob"} {
		if err := nullableString(provenance[key], path+".provenance."+key); err != nil {
			return err
		}
	}
	if err := stringArray(provenance["sources"], path+".provenance.sources"); err != nil {
		return err
	}
	return nil
}

func exactObject(value any, path string, properties ...string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an object", path)
	}
	allowed := make(map[string]struct{}, len(properties))
	for _, property := range properties {
		allowed[property] = struct{}{}
		if _, ok := object[property]; !ok {
			return nil, fmt.Errorf("%s is missing required property %q", path, property)
		}
	}
	for property := range object {
		if _, ok := allowed[property]; !ok {
			return nil, fmt.Errorf("%s contains undeclared property %q", path, property)
		}
	}
	return object, nil
}

func requiredString(object map[string]any, key, path string) error {
	if _, ok := object[key].(string); !ok {
		return fmt.Errorf("%s must be a string", path)
	}
	return nil
}

func nullableString(value any, path string) error {
	if value == nil {
		return nil
	}
	if _, ok := value.(string); !ok {
		return fmt.Errorf("%s must be a string or null", path)
	}
	return nil
}

func requiredBool(object map[string]any, key, path string) error {
	if _, ok := object[key].(bool); !ok {
		return fmt.Errorf("%s must be a boolean", path)
	}
	return nil
}

func nullableBool(value any, path string) error {
	if value == nil {
		return nil
	}
	if _, ok := value.(bool); !ok {
		return fmt.Errorf("%s must be a boolean or null", path)
	}
	return nil
}

func requiredArray(object map[string]any, key, path string) ([]any, error) {
	array, ok := object[key].([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array", path)
	}
	return array, nil
}

func stringArray(value any, path string) error {
	array, ok := value.([]any)
	if !ok {
		return fmt.Errorf("%s must be an array", path)
	}
	for i, item := range array {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("%s[%d] must be a string", path, i)
		}
	}
	return nil
}

func integerProperty(object map[string]any, key, path string, minimum, maximum int64, nullable bool) error {
	value := object[key]
	if value == nil {
		if nullable {
			return nil
		}
		return fmt.Errorf("%s must be an integer", path)
	}
	number, ok := value.(json.Number)
	if !ok {
		return fmt.Errorf("%s must be an integer", path)
	}
	integer, err := parseJSONInteger(number.String())
	if err != nil {
		return fmt.Errorf("%s must be an exact integer: %w", path, err)
	}
	if integer < minimum || integer > maximum {
		return fmt.Errorf("%s is outside the supported integer range", path)
	}
	object[key] = json.Number(strconv.FormatInt(integer, 10))
	return nil
}

func nullableIntervals(value any, path string) error {
	if value == nil {
		return nil
	}
	intervals, ok := value.([]any)
	if !ok {
		return fmt.Errorf("%s must be an array or null", path)
	}
	for i, item := range intervals {
		pair, ok := item.([]any)
		if !ok {
			return fmt.Errorf("%s[%d] must be a two-element integer array", path, i)
		}
		if len(pair) != 2 {
			return fmt.Errorf("%s[%d] must contain exactly two integers", path, i)
		}
		for j, endpoint := range pair {
			number, ok := endpoint.(json.Number)
			if !ok {
				return fmt.Errorf("%s[%d][%d] must be an integer", path, i, j)
			}
			integer, err := parseJSONInteger(number.String())
			if err != nil || integer < 1 {
				return fmt.Errorf("%s[%d][%d] must be a positive exact integer", path, i, j)
			}
			pair[j] = json.Number(strconv.FormatInt(integer, 10))
		}
	}
	return nil
}

func nullableIntegerArray(value any, path string, minimum int64) error {
	if value == nil {
		return nil
	}
	array, ok := value.([]any)
	if !ok {
		return fmt.Errorf("%s must be an array or null", path)
	}
	for i, item := range array {
		number, ok := item.(json.Number)
		if !ok {
			return fmt.Errorf("%s[%d] must be an integer", path, i)
		}
		integer, err := parseJSONInteger(number.String())
		if err != nil || integer < minimum {
			return fmt.Errorf("%s[%d] is outside the supported integer range", path, i)
		}
		array[i] = json.Number(strconv.FormatInt(integer, 10))
	}
	return nil
}

func parseJSONInteger(value string) (int64, error) {
	if value == "" {
		return 0, errors.New("empty number")
	}
	negative := value[0] == '-'
	if negative {
		value = value[1:]
	}
	if value == "" {
		return 0, errors.New("missing number digits")
	}

	exponentText := ""
	if index := strings.IndexAny(value, "eE"); index >= 0 {
		exponentText = value[index+1:]
		value = value[:index]
	}
	decimalPoint := strings.IndexByte(value, '.')
	fractionalDigits := int64(0)
	if decimalPoint >= 0 {
		fractionalDigits = int64(len(value) - decimalPoint - 1)
		value = value[:decimalPoint] + value[decimalPoint+1:]
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 0, errors.New("invalid numeric digit")
		}
	}
	if strings.Trim(value, "0") == "" {
		return 0, nil
	}

	exponent := int64(0)
	if exponentText != "" {
		exponentNegative := false
		if exponentText[0] == '+' || exponentText[0] == '-' {
			exponentNegative = exponentText[0] == '-'
			exponentText = exponentText[1:]
		}
		if exponentText == "" {
			return 0, errors.New("missing exponent digits")
		}
		limit := int64(len(value))
		if limit <= math.MaxInt64-32 {
			limit += 32
		}
		for _, digit := range exponentText {
			if digit < '0' || digit > '9' {
				return 0, errors.New("invalid exponent")
			}
			next := int64(digit - '0')
			if exponent > (limit-next)/10 {
				exponent = limit + 1
				break
			}
			exponent = exponent*10 + next
		}
		if exponent > limit {
			if exponentNegative {
				return 0, errors.New("number is not integral")
			}
			return 0, errors.New("integer is out of range")
		}
		if exponentNegative {
			exponent = -exponent
		}
	}

	scale := exponent - fractionalDigits
	if scale < 0 {
		remove := -scale
		if remove > int64(len(value)) {
			return 0, errors.New("number is not integral")
		}
		cut := len(value) - int(remove)
		if strings.Trim(value[cut:], "0") != "" {
			return 0, errors.New("number is not integral")
		}
		value = value[:cut]
	} else if scale > 0 {
		if scale > 19 {
			return 0, errors.New("integer is out of range")
		}
		value += strings.Repeat("0", int(scale))
	}
	value = strings.TrimLeft(value, "0")
	if value == "" {
		return 0, nil
	}
	if negative {
		value = "-" + value
	}
	integer, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, errors.New("integer is out of range")
	}
	return integer, nil
}
