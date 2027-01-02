package depapi

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const codecPy = `from decimal import Decimal


class MoneyCodec:
    def encode(self, value: Decimal) -> str:
        return str(value)

    def decode(self, raw):
        if isinstance(raw, str):
            return Decimal(raw)
        return raw
`

const framePy = `import pyarrow as pa
import pandas as pd

SCHEMA = pa.schema([pa.field("id", pa.int64())])


def load(frame):
    table = pa.Table.from_pandas(frame)
    return table.to_pandas()
`

func cited(o BoundaryObligation) string {
	var out []string
	for _, c := range o.Citations {
		out = append(out, fmt.Sprintf("%s:%d", c.File, c.Line))
	}
	return strings.Join(out, " ")
}

func TestDeriveBoundaryObligations_SerializerAndSchema(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"app/codec.py": codecPy, "app/frame.py": framePy, "app/plain.py": "def add(a, b):\n    return a + b\n"})
	got := DeriveBoundaryObligations(root, []string{"app/frame.py", "app/codec.py", "app/plain.py", "../outside.py"})
	if len(got) != 2 {
		t.Fatalf("obligations %+v", got)
	}
	if got[0].Kind != KindSerializerCoincidence || got[0].Rank != 1 || cited(got[0]) != "app/codec.py:4 app/codec.py:5 app/codec.py:9" {
		t.Errorf("serializer: %s %s", got[0].Kind, cited(got[0]))
	}
	if got[0].Citations[2].Snippet != "if isinstance(raw, str):" {
		t.Errorf("snippet %q", got[0].Citations[2].Snippet)
	}
	if got[1].Kind != KindSchemaRoundTrip || got[1].Rank != 2 || cited(got[1]) != "app/frame.py:4 app/frame.py:8" {
		t.Errorf("schema: %s %s", got[1].Kind, cited(got[1]))
	}
	if all := DeriveBoundaryObligations(root, nil); !reflect.DeepEqual(all, got) {
		t.Errorf("the whole root gives %+v", all)
	}
}

func TestDeriveBoundaryObligations_JVMAndHTTP(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"src/IdConverter.java": "public class IdConverter implements AttributeConverter<UUID, String> {\n" +
			"    public String convertToDatabaseColumn(UUID id) { return id.toString(); }\n" +
			"    public UUID convertToEntityAttribute(String s) { return UUID.fromString(s); }\n}\n",
		"api.py": "app = FastAPI()\n\nclass Out(BaseModel):\n    at: datetime\n    note: Optional[str] = None\n",
	})
	got := DeriveBoundaryObligations(root, nil)
	if len(got) != 2 || got[0].Kind != KindSerializerCoincidence || got[1].Kind != KindHTTPBoundary || cited(got[1]) != "api.py:4 api.py:5" {
		t.Errorf("obligations %+v", got)
	}
}

func TestDeriveBoundaryObligations_TopFiveInAFixedOrder(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{}
	var names []string
	for i := range 8 {
		name := fmt.Sprintf("c%d.py", i)
		files[name], names = codecPy, append(names, name)
	}
	write(t, root, files)
	got := DeriveBoundaryObligations(root, names)
	if len(got) != MaxObligations {
		t.Fatalf("%d obligations", len(got))
	}
	for i, o := range got {
		if o.Rank != i+1 || o.Citations[0].File != names[i] {
			t.Errorf("rank %d: %+v", i, o)
		}
	}
	slices.Reverse(names)
	if again := DeriveBoundaryObligations(root, names); !reflect.DeepEqual(again, got) {
		t.Error("the order of the files given changed the result")
	}
}
