package postgres

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// encodeCSV writes rows in the CSV dialect of COPY: NULL is an unquoted
// empty field, every other value is quoted, so empty strings stay strings.
func encodeCSV(rows [][]any) (string, error) {
	var b strings.Builder
	for _, row := range rows {
		for i, v := range row {
			if i > 0 {
				b.WriteByte(',')
			}
			if v == nil {
				continue
			}
			text, err := toText(v)
			if err != nil {
				return "", err
			}
			b.WriteByte('"')
			b.WriteString(strings.ReplaceAll(text, `"`, `""`))
			b.WriteByte('"')
		}
		b.WriteByte('\n')
	}

	return b.String(), nil
}

// toText renders a value the way PostgreSQL parses it as input.
func toText(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case bool:
		if v {
			return "t", nil
		}

		return "f", nil
	case int:
		return strconv.Itoa(v), nil
	case int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(v), nil
	case float32:
		return strconv.FormatFloat(float64(v), 'g', -1, 32), nil
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case time.Time:
		return v.Format("2006-01-02 15:04:05.999999999Z07:00"), nil
	case []byte:
		return `\x` + hex.EncodeToString(v), nil
	case fmt.Stringer:
		return v.String(), nil
	default:
		return "", fmt.Errorf("unsupported value %v (%T)", v, v)
	}
}
