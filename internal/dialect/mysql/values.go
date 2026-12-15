package mysql

import (
	"fmt"
	"time"

	"github.com/guiyomh/charlatan/internal/dialect/sqlutil"
)

// convertRow adapts values to MySQL and estimates their size in a statement.
//
// Generators often give dates as RFC 3339 text ("2006-01-02T15:04:05Z"),
// which MySQL rejects for DATE/DATETIME/TIMESTAMP columns in strict mode:
// such strings are parsed into time.Time, which the driver formats properly.
func convertRow(row []any, types []string) (values []any, size int, err error) {
	values = make([]any, len(row))
	for i, v := range row {
		v = sqlutil.ParseTemporal(v, types[i])
		switch v := v.(type) {
		case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			size += 24
		case string:
			size += len(v)*2 + 2 // escaped in the worst case
		case []byte:
			size += len(v)*2 + 3
		case time.Time:
			size += 32
		default:
			return nil, 0, fmt.Errorf("unsupported value %v (%T)", v, v)
		}
		values[i] = v
		size += 2 // separator
	}

	return values, size, nil
}
