package litellm

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/revenium/revenium-go-sdk/core"
)

const (
	usageBlock       = "usage"
	groqExtrasBlock  = "x_groq"
	detailsSuffix    = "_details"
	tokenCountSuffix = "_tokens"

	deepestCountObject       = 4
	largestExactFloatInteger = 1 << 53
)

func decodeReply(body []byte, out any) (leftOut []string, err error) {
	strictErr := json.Unmarshal(body, out)
	var wrongType *json.UnmarshalTypeError
	if !errors.As(strictErr, &wrongType) {
		return nil, strictErr
	}

	repair := &countRepair{}
	repaired := repair.object(body, "", 0)
	reflect.ValueOf(out).Elem().SetZero()
	if json.Unmarshal(repaired, out) != nil {
		return nil, strictErr
	}
	slices.Sort(repair.leftOut)
	return repair.leftOut, nil
}

func warnOfLeftOutCounts(leftOut []string) {
	core.Warn("LiteLLM reported token counts that are not whole numbers; leaving them out: %q", leftOut)
}

type countRepair struct {
	leftOut []string
}

func (c *countRepair) object(raw json.RawMessage, place string, depth int) json.RawMessage {
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil || members == nil {
		return raw
	}
	for name, value := range members {
		lower := strings.ToLower(name)
		switch {
		case depth > 0 && strings.HasSuffix(lower, tokenCountSuffix):
			c.count(members, name, place+lower)
		case depth < deepestCountObject && holdsCounts(lower, depth):
			members[name] = c.object(value, place+lower+".", depth+1)
		}
	}
	repaired, err := json.Marshal(members)
	if err != nil {
		return raw
	}
	return repaired
}

func (c *countRepair) count(members map[string]json.RawMessage, name, place string) {
	value := members[name]
	if string(value) == "null" {
		return
	}
	if number, ok := wholeNumber(value); ok {
		members[name] = json.RawMessage(strconv.FormatInt(number, 10))
		return
	}
	delete(members, name)
	c.leftOut = append(c.leftOut, place)
}

func holdsCounts(name string, depth int) bool {
	if depth == 0 {
		return name == usageBlock || name == groqExtrasBlock
	}
	return name == usageBlock || strings.HasSuffix(name, detailsSuffix)
}

func wholeNumber(raw json.RawMessage) (int64, bool) {
	if number, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return number, true
	}
	number, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || math.Trunc(number) != number || math.Abs(number) > largestExactFloatInteger {
		return 0, false
	}
	return int64(number), true
}
