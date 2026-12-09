package usage

import "errors"

// errMalformedPB marks a protobuf message the reader cannot follow. A row
// with malformed data is skipped, never a panic.
var errMalformedPB = errors.New("usage: malformed protobuf")

// pbField is one decoded protobuf field. value holds wire type 0; data holds
// wire types 1, 2 and 5.
type pbField struct {
	num   int
	wire  int
	value uint64
	data  []byte
}

// pbFields decodes a protobuf message, skipping fields of unknown numbers but
// rejecting unknown wire types, truncated varints and lengths past the end.
func pbFields(data []byte) ([]pbField, error) {
	var fields []pbField
	for len(data) > 0 {
		key, n, ok := pbVarint(data)
		if !ok {
			return nil, errMalformedPB
		}
		data = data[n:]
		num := int(key >> 3)
		wire := int(key & 7)
		if num == 0 {
			return nil, errMalformedPB
		}
		switch wire {
		case 0:
			value, n, ok := pbVarint(data)
			if !ok {
				return nil, errMalformedPB
			}
			fields = append(fields, pbField{num: num, wire: wire, value: value})
			data = data[n:]
		case 1:
			if len(data) < 8 {
				return nil, errMalformedPB
			}
			fields = append(fields, pbField{num: num, wire: wire, data: data[:8]})
			data = data[8:]
		case 2:
			length, n, ok := pbVarint(data)
			if !ok {
				return nil, errMalformedPB
			}
			data = data[n:]
			if length > uint64(len(data)) {
				return nil, errMalformedPB
			}
			fields = append(fields, pbField{num: num, wire: wire, data: data[:length]})
			data = data[length:]
		case 5:
			if len(data) < 4 {
				return nil, errMalformedPB
			}
			fields = append(fields, pbField{num: num, wire: wire, data: data[:4]})
			data = data[4:]
		default:
			return nil, errMalformedPB
		}
	}
	return fields, nil
}

// pbVarint decodes one varint and returns its value and byte count.
func pbVarint(data []byte) (uint64, int, bool) {
	var value uint64
	var shift uint
	for i := 0; i < len(data); i++ {
		b := data[i]
		if shift >= 64 {
			return 0, 0, false
		}
		value |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return value, i + 1, true
		}
		shift += 7
	}
	return 0, 0, false
}

// pbPackedVarints decodes a length-delimited field of repeated varints.
func pbPackedVarints(data []byte) ([]uint64, bool) {
	var values []uint64
	for len(data) > 0 {
		value, n, ok := pbVarint(data)
		if !ok {
			return nil, false
		}
		values = append(values, value)
		data = data[n:]
	}
	return values, true
}
