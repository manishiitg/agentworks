package server

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sync"
)

// Decoding team.json was over a tenth of the server's CPU: many requests read
// every Team, several times each (#2989). The file is still read every time and
// a decoded record is reused only while its bytes are unchanged, so a change to
// membership or sharing applies on the very next read. Callers change what they
// get back, so each one receives its own deep copy.
type crewTeamDecodedRecord struct {
	raw    []byte
	team   crewTeam
	legacy bool
}

var crewTeamDecoded sync.Map // team.json path -> *crewTeamDecodedRecord

func decodeCrewTeamRecord(path string, raw []byte) (crewTeam, error) {
	t, _, err := decodeCrewTeamRecordVersion(path, raw)
	return t, err
}

func decodeCrewTeamRecordVersion(path string, raw []byte) (crewTeam, bool, error) {
	if cached, ok := crewTeamDecoded.Load(path); ok {
		if record := cached.(*crewTeamDecodedRecord); bytes.Equal(record.raw, raw) {
			return cloneCrewTeamRecord(record.team), record.legacy, nil
		}
	}
	var t crewTeam
	if err := json.Unmarshal(raw, &t); err != nil {
		return t, false, err
	}
	legacy := t.SharingModel == 0
	if legacy {
		// Don't rewrite records with unrecognized fields or unreadable old
		// pairs on a read. Keep the normal in-memory fallback for those.
		// The retired session also contained joiners and timestamps. Only its
		// scope and chosen IDs are part of Pair today (#8197).
		var old struct {
			crewTeam
			Pairs        json.RawMessage `json:"pairs"`
			PairRequests json.RawMessage `json:"pair_requests"`
			Agents       map[string]struct {
				crewTeamRegisteredAgent
				ChatTeam   bool     `json:"chat_team"`
				ChatPeople []string `json:"chat_people"`
			} `json:"agents"`
		}
		var pairs map[string]crewTeamOldPair
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&old) != nil || (len(old.Pairs) > 0 && json.Unmarshal(old.Pairs, &pairs) != nil) {
			legacy = false
			logOnChangeEvery("sharing_model_skip|"+t.ProjectID, logOnChangeSteady, "[CREW_TEAM] event=sharing_model_skipped project=%s reason=unrecognized_record", t.ProjectID)
			pairs = crewTeamSavedPairs(raw, t)
		}
		t = t.withSharingModel(pairs)
	}
	crewTeamDecoded.Store(path, &crewTeamDecodedRecord{raw: raw, team: t, legacy: legacy})
	return cloneCrewTeamRecord(t), legacy, nil
}

// cloneCrewTeamRecord walks the type, so a field added to the record later is
// copied without a change here. Unexported fields are copied by value, which is
// enough for decoded data: the decoder cannot fill them except inside types
// such as time.Time that are safe to copy.
func cloneCrewTeamRecord(t crewTeam) crewTeam {
	var out crewTeam
	deepCopyValue(reflect.ValueOf(&out).Elem(), reflect.ValueOf(&t).Elem())
	return out
}

// deepCopyValue makes dst (settable, same type) share no memory with src that
// can be changed through exported fields.
func deepCopyValue(dst, src reflect.Value) {
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		next := reflect.New(src.Type().Elem())
		deepCopyValue(next.Elem(), src.Elem())
		dst.Set(next)
	case reflect.Slice:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		// dst may still share src's array (a struct is copied whole first), so
		// detach it. Growing in place saves the allocation MakeSlice adds.
		n := src.Len()
		if n == 0 {
			dst.Set(reflect.MakeSlice(src.Type(), 0, 0))
			return
		}
		dst.SetZero()
		dst.Grow(n)
		dst.SetLen(n)
		if plainKind(src.Type().Elem().Kind()) {
			reflect.Copy(dst, src)
			return
		}
		for i := 0; i < n; i++ {
			deepCopyValue(dst.Index(i), src.Index(i))
		}
	case reflect.Map:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		next := reflect.MakeMapWithSize(src.Type(), src.Len())
		// Reused holders: it.Key() and it.Value() would allocate for every entry.
		key := reflect.New(src.Type().Key()).Elem()
		from := reflect.New(src.Type().Elem()).Elem()
		value := reflect.New(src.Type().Elem()).Elem()
		for it := src.MapRange(); it.Next(); {
			key.SetIterKey(it)
			from.SetIterValue(it)
			value.SetZero()
			deepCopyValue(value, from)
			next.SetMapIndex(key, value)
		}
		dst.Set(next)
	case reflect.Array:
		for i := 0; i < src.Len(); i++ {
			deepCopyValue(dst.Index(i), src.Index(i))
		}
	case reflect.Struct:
		dst.Set(src)
		for i := 0; i < src.NumField(); i++ {
			if src.Type().Field(i).IsExported() && !plainKind(src.Field(i).Kind()) {
				deepCopyValue(dst.Field(i), src.Field(i))
			}
		}
	case reflect.Interface:
		if src.IsNil() {
			dst.SetZero()
			return
		}
		next := reflect.New(src.Elem().Type()).Elem()
		deepCopyValue(next, src.Elem())
		dst.Set(next)
	default:
		dst.Set(src)
	}
}

func plainKind(k reflect.Kind) bool {
	switch k {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.String:
		return true
	}
	return false
}

// crewTeamOldPair is a removed live Pair session (#5108) of an unmoved record, read only for its one-off move (#8197).
type crewTeamOldPair struct {
	Scope  string   `json:"scope"`
	People []string `json:"people,omitempty"`
}

// crewTeamSavedPairs reads the removed Pair sessions of an unmoved record (#8197): each becomes the agent's Pair.
func crewTeamSavedPairs(raw []byte, t crewTeam) map[string]crewTeamOldPair {
	if t.SharingModel >= crewTeamSharingModel {
		return nil
	}
	var old struct {
		Pairs map[string]crewTeamOldPair `json:"pairs"`
	}
	if json.Unmarshal(raw, &old) != nil {
		return nil
	}
	return old.Pairs
}
