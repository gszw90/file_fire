package model

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm/schema"
)

// TimeLayout stores times as fixed-width UTC ISO-8601 text (millisecond
// precision), so SQL text comparison matches chronological order.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// TS 将时间格式化为存储和比较格式。
func TS(timestamp time.Time) string { return timestamp.UTC().Format(TimeLayout) }

func init() {
	schema.RegisterSerializer("isotime", isoTime{})
	schema.RegisterSerializer("nullstr", nullStr{})
}

// isoTime is the GORM serializer behind `gorm:"serializer:isotime"` for
// time.Time and sql.NullTime fields; an unset sql.NullTime stores NULL.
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
	if field.FieldType == reflect.TypeFor[sql.NullTime]() {
		return field.Set(ctx, dst, NullTime(t))
	}
	return field.Set(ctx, dst, t)
}

func (isoTime) Value(_ context.Context, _ *schema.Field, _ reflect.Value, value any) (any, error) {
	switch t := value.(type) {
	case time.Time:
		return TS(t), nil
	case sql.NullTime:
		if !t.Valid {
			return nil, nil
		}
		return TS(t.Time), nil
	}
	return nil, fmt.Errorf("isotime: unsupported %T", value)
}

// nullStr is the GORM serializer behind `gorm:"serializer:nullstr"` for
// nullable string columns: "" stores NULL and NULL reads as "".
type nullStr struct{}

func (nullStr) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	switch v := dbValue.(type) {
	case nil:
		return field.Set(ctx, dst, "")
	case string:
		return field.Set(ctx, dst, v)
	case []byte:
		return field.Set(ctx, dst, string(v))
	}
	return fmt.Errorf("nullstr: unsupported %T", dbValue)
}

func (nullStr) Value(_ context.Context, _ *schema.Field, _ reflect.Value, value any) (any, error) {
	if s, _ := value.(string); s != "" {
		return s, nil
	}
	return nil, nil
}
