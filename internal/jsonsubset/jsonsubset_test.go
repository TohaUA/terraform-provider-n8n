package jsonsubset

import "testing"

func TestContainsJSON(t *testing.T) {
	for name, tc := range map[string]struct {
		remote, configured string
		want               bool
	}{
		"identical":               {`{"a":1}`, `{"a":1}`, true},
		"key order":               {`{"a":1,"b":2}`, `{"b":2,"a":1}`, true},
		"added key":               {`{"a":1,"b":2}`, `{"a":1}`, true},
		"added nested key":        {`{"n":[{"x":1,"id":"g"}]}`, `{"n":[{"x":1}]}`, true},
		"changed value":           {`{"a":1}`, `{"a":2}`, false},
		"changed nested value":    {`{"n":[{"x":1}]}`, `{"n":[{"x":2}]}`, false},
		"key missing from remote": {`{"a":1}`, `{"a":1,"b":2}`, false},
		"remote array longer":     {`{"n":[1,2]}`, `{"n":[1]}`, false},
		"remote array shorter":    {`{"n":[1]}`, `{"n":[1,2]}`, false},
		"array order":             {`[1,2]`, `[2,1]`, false},
		"integer and float form":  {`{"a":1.0}`, `{"a":1}`, true},
		"exponent form":           {`{"a":1e2}`, `{"a":100}`, true},
		"large integers":          {`{"a":9007199254740993}`, `{"a":9007199254740992}`, false},
		"number and string":       {`{"a":"1"}`, `{"a":1}`, false},
		"null and null":           {`{"a":null}`, `{"a":null}`, true},
		"null and absent":         {`{}`, `{"a":null}`, false},
		"null and value":          {`{"a":1}`, `{"a":null}`, false},
		"empty nodes":             {`{"nodes":[]}`, `{"nodes":[]}`, true},
		"object and array":        {`{"a":[]}`, `{"a":{}}`, false},
		"duplicate node names":    {`{"nodes":[{"name":"A","p":1},{"name":"A","p":2}]}`, `{"nodes":[{"name":"A","p":1},{"name":"A","p":2}]}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ContainsJSON(tc.remote, tc.configured)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("ContainsJSON(%s, %s) = %v, want %v", tc.remote, tc.configured, got, tc.want)
			}
		})
	}
}

func TestContainsRounded(t *testing.T) {
	for name, tc := range map[string]struct {
		remote, configured string
		want               bool
	}{
		"rounded integer":         {`{"a":[{"b":9007199254740992}]}`, `{"a":[{"b":9007199254740993}]}`, true},
		"rounded fraction":        {`0.12345678901234568`, `0.12345678901234567890`, true},
		"next float":              {`9007199254740994`, `9007199254740993`, false},
		"ordinary change":         {`1`, `2`, false},
		"too large for a float":   {`1e400`, `1e401`, false},
		"number and string":       {`"9007199254740992"`, `9007199254740993`, false},
		"added key":               {`{"a":9007199254740992,"b":1}`, `{"a":9007199254740993}`, true},
		"key missing from remote": {`{}`, `{"a":9007199254740993}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			remote, err := Decode(tc.remote)
			if err != nil {
				t.Fatal(err)
			}
			configured, err := Decode(tc.configured)
			if err != nil {
				t.Fatal(err)
			}
			if got := ContainsRounded(remote, configured); got != tc.want {
				t.Errorf("ContainsRounded(%s, %s) = %v, want %v", tc.remote, tc.configured, got, tc.want)
			}
		})
	}
}

func TestContainsJSON_InvalidInput(t *testing.T) {
	for _, in := range []string{``, `{`, `{} {}`, `nope`} {
		if _, err := ContainsJSON(in, `{}`); err == nil {
			t.Errorf("remote %q: want error", in)
		}
		if _, err := ContainsJSON(`{}`, in); err == nil {
			t.Errorf("configured %q: want error", in)
		}
	}
}
