//go:build !darwin && !linux

package server

import (
	"os"
	"reflect"
)

func hotChangeTime(info os.FileInfo) ([2]int64, bool) {
	if info == nil {
		return [2]int64{}, false
	}
	value := reflect.ValueOf(info.Sys())
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return [2]int64{}, false
	}
	for _, name := range []string{"Ctim", "Ctimespec"} {
		field := value.FieldByName(name)
		if field.IsValid() && field.Kind() == reflect.Struct {
			sec, nsec := field.FieldByName("Sec"), field.FieldByName("Nsec")
			if sec.IsValid() && nsec.IsValid() && sec.CanInt() && nsec.CanInt() {
				return [2]int64{sec.Int(), nsec.Int()}, true
			}
		}
	}
	return [2]int64{}, false
}
