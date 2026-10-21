package model

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm/schema"
)

// TimeLayout stores times as fixed-width UTC ISO-8601 text (millisecond
// precision), so SQL text comparison matches chronological order.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// TS formats t for storage and for SQL comparisons.
func TS(t time.Time) string { return t.UTC().Format(TimeLayout) }

func init() { schema.RegisterSerializer("isotime", isoTime{}) }

// isoTime is the GORM serializer behind `gorm:"serializer:isotime"` for
// time.Time and *time.Time fields; nil pointers store NULL.
type isoTime struct{}

func (isoTime) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	var t time.Time
	switch v := dbValue.(type) {
	case nil:
		return nil
	case string:
		p, err := time.Parse(TimeLayout, v)
		if err != nil {
			return err
		}
		t = p.UTC()
	case []byte:
		p, err := time.Parse(TimeLayout, string(v))
		if err != nil {
			return err
		}
		t = p.UTC()
	case time.Time:
		t = v.UTC()
	default:
		return fmt.Errorf("isotime: unsupported %T", dbValue)
	}
	if field.FieldType.Kind() == reflect.Pointer {
		return field.Set(ctx, dst, &t)
	}
	return field.Set(ctx, dst, t)
}

func (isoTime) Value(_ context.Context, _ *schema.Field, _ reflect.Value, v any) (any, error) {
	switch t := v.(type) {
	case time.Time:
		return TS(t), nil
	case *time.Time:
		if t == nil {
			return nil, nil
		}
		return TS(*t), nil
	}
	return nil, fmt.Errorf("isotime: unsupported %T", v)
}
