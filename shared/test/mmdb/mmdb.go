// Package mmdb writes small MaxMind DB (.mmdb) files for tests: a real file in the format the GeoIP readers
// open (geoip2.Open), with a few IPv4 networks mapped to a country, region and city. No vendor database is
// downloaded or checked in for tests; this writes just enough of the format
// (https://maxmind.github.io/MaxMind-DB/) for City lookups: an IPv4 search tree with 24-bit records, a data
// section of maps, strings and arrays, and the metadata.
package mmdb

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"sort"
	"time"
)

// Record maps an IPv4 network (CIDR) to a place. Region and City may be empty (a Country database has
// neither).
type Record struct {
	Network string
	Country string
	Region  string
	City    string
}

// Write writes an IPv4 database of type dbType (e.g. "GeoLite2-City", "DBIP-Country-Lite") built at built to
// path. Addresses outside every record's network resolve to nothing.
func Write(path, dbType string, built time.Time, recs ...Record) error {
	b, err := Build(dbType, built, recs...)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// Build is Write without the file: the database's bytes.
func Build(dbType string, built time.Time, recs ...Record) ([]byte, error) {
	// the search tree: a binary trie over the address bits; a leaf is a data record
	type node struct{ child [2]int } // 0 = empty, > 0 = node index + 1, < 0 = -(data index + 1)
	nodes := []node{{}}
	var data bytes.Buffer
	var offsets []int
	for _, r := range recs {
		_, network, err := net.ParseCIDR(r.Network)
		if err != nil {
			return nil, err
		}
		ip := network.IP.To4()
		if ip == nil {
			return nil, fmt.Errorf("mmdb: %s is not an IPv4 network", r.Network)
		}
		bits, _ := network.Mask.Size()
		if bits == 0 {
			return nil, fmt.Errorf("mmdb: %s: a /0 network is not supported", r.Network)
		}
		offsets = append(offsets, data.Len())
		encode(&data, place(r))
		leaf := -len(offsets)
		n := 0
		for i := 0; i < bits; i++ {
			bit := int(ip[i/8]>>(7-uint(i%8))) & 1
			if i == bits-1 {
				nodes[n].child[bit] = leaf
				break
			}
			next := nodes[n].child[bit]
			if next <= 0 {
				nodes = append(nodes, node{})
				next = len(nodes)
				nodes[n].child[bit] = next
			}
			n = next - 1
		}
	}

	count := len(nodes)
	var out bytes.Buffer
	for _, n := range nodes {
		for _, c := range n.child {
			var v int
			switch {
			case c == 0:
				v = count // "no data"
			case c > 0:
				v = c - 1
			default:
				v = count + 16 + offsets[-c-1]
			}
			if v >= 1<<24 {
				return nil, fmt.Errorf("mmdb: record value %d does not fit 24 bits", v)
			}
			out.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)})
		}
	}
	out.Write(make([]byte, 16)) // the data section separator
	out.Write(data.Bytes())
	out.WriteString("\xAB\xCD\xEFMaxMind.com")
	encode(&out, map[string]any{
		"node_count":                  uint32(count),
		"record_size":                 uint16(24),
		"ip_version":                  uint16(4),
		"database_type":               dbType,
		"languages":                   []any{"en"},
		"binary_format_major_version": uint16(2),
		"binary_format_minor_version": uint16(0),
		"build_epoch":                 uint64(built.Unix()),
		"description":                 map[string]any{"en": "lnk.by test database"},
	})
	return out.Bytes(), nil
}

// place is a record's data in the GeoIP2 City layout (the subset geoip2.City reads that lookups use).
func place(r Record) map[string]any {
	m := map[string]any{"country": map[string]any{"iso_code": r.Country}}
	if r.City != "" {
		m["city"] = map[string]any{"names": map[string]any{"en": r.City}}
	}
	if r.Region != "" {
		m["subdivisions"] = []any{map[string]any{"names": map[string]any{"en": r.Region}}}
	}
	return m
}

// Data field types (the 3-bit type in the control byte; 0 means an extended type in the next byte).
const (
	typeString = 2
	typeUint16 = 5
	typeUint32 = 6
	typeMap    = 7
	typeUint64 = 9  // extended
	typeArray  = 11 // extended
)

func encode(w *bytes.Buffer, v any) {
	switch v := v.(type) {
	case string:
		control(w, typeString, len(v))
		w.WriteString(v)
	case uint16:
		uintField(w, typeUint16, uint64(v))
	case uint32:
		uintField(w, typeUint32, uint64(v))
	case uint64:
		uintField(w, typeUint64, v)
	case []any:
		control(w, typeArray, len(v))
		for _, e := range v {
			encode(w, e)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		control(w, typeMap, len(keys))
		for _, k := range keys {
			encode(w, k)
			encode(w, v[k])
		}
	default:
		panic(fmt.Sprintf("mmdb: cannot encode %T", v))
	}
}

// uintField writes an unsigned integer in as few big-endian bytes as it needs.
func uintField(w *bytes.Buffer, typ int, v uint64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	i := 0
	for i < 8 && b[i] == 0 {
		i++
	}
	control(w, typ, 8-i)
	w.Write(b[i:])
}

// control writes a field's control byte (type and size), the extended type byte and the size extension.
func control(w *bytes.Buffer, typ, size int) {
	t := typ
	if typ > 7 {
		t = 0
	}
	var ext []byte
	switch {
	case size < 29:
	case size < 29+256:
		ext = []byte{byte(size - 29)}
		size = 29
	case size < 285+65536:
		s := size - 285
		ext = []byte{byte(s >> 8), byte(s)}
		size = 30
	default:
		s := size - 65821
		ext = []byte{byte(s >> 16), byte(s >> 8), byte(s)}
		size = 31
	}
	w.WriteByte(byte(t<<5 | size))
	if typ > 7 {
		w.WriteByte(byte(typ - 7))
	}
	w.Write(ext)
}
