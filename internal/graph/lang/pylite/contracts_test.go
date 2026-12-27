package pylite

import (
	"strings"
	"testing"
)

// TestVD1a_WhatALiteralSays: a route a decorator serves, a request a client
// makes and an event published or taken are each read from the literal that
// is the whole first argument, and nothing else a string holds is.
func TestVD1a_WhatALiteralSays(t *testing.T) {
	for _, c := range []struct{ why, src, want string }{
		{"a route", `@app.get("/items/{item}")`, "exposes GET:/items/{}"},
		{"each method", "@router.post('/a')\n@router.put('/b')\n@router.patch('/c')\n@router.delete('/d')\n@router.head('/e')",
			"exposes POST:/a, exposes PUT:/b, exposes PATCH:/c, exposes DELETE:/d"},
		{"a router's prefix", "router = Router(tags=[f(1)], prefix=\"/items\")\n@router.get(\"/{id}\", code=200)\n@app.get(\"/x\")",
			"exposes GET:/items/{}, exposes GET:/x"},
		{"a prefix of another call", "log(prefix='/x')\n@app.get('/y')", "exposes GET:/y"},
		{"a method call that is no decorator serves nothing", `cache.get("/items")`, ""},
		{"a request", "requests.get('/a')\nhttpx.post('/b', json=x)\nself.http_client.delete('/c')", "consumes GET:/a, consumes POST:/b, consumes DELETE:/c"},
		{"a base by name", "requests.get(f\"{conf.ONE_URL}/s/{sid}?k={tlcanary}\")\nrequests.get(BASE + '/x')\nrequests.get(f'{pick()}/y')\nrequests.get(f'{one or TWO}/z')",
			"consumes GET:/s/{} from ONE_URL, consumes GET:/x from BASE, consumes GET:/y, consumes GET:/z"},
		{"no user, password or query", "requests.get('https://u:tlcanary@localhost/v1/x?key=tlcanary')", "consumes GET:/v1/x from localhost"},
		{"a literal that is not the whole address", "requests.get('/a' + b)\nrequests.get('/a/%s' % b)\nrequests.get('/a' '/b')\nrequests.get(x, '/c')\nrequests.get(f'{B}/{{c}}')", ""},
		{"no path", "requests.get('items')\nrequests.get('/a b')\n@app.get('items')", ""},
		{"events", "bus.publish('item.paid', x)\nbus.emit('made')\nbus.subscribe('item.paid', f)\n@bus.on('made')", "publishes item.paid, publishes made, subscribes item.paid, subscribes made"},
		{"what is no event", "bus.publish('two words')\nbus.publish(f'a.{b}')\nbus.on('x', f)\nbus.publish(T + 'x')\npublish('x')\nbus.publish('')", ""},
		{"a comment and a string hold no call", "# @app.get('/a')\nx = \"@app.get('/b')\"", ""},
	} {
		var got []string
		for _, r := range contracts(c.src) {
			line := string(r.pred) + " " + r.name
			if r.base != "" {
				line += " from " + r.base
			}
			got = append(got, line)
		}
		if g := strings.Join(got, ", "); g != c.want {
			t.Errorf("%s: got %q, want %q", c.why, g, c.want)
		}
	}
}

// TestContracts_ARequestUrllibBuilds: urllib.request.Request(url, ...) is a
// request of the method it names, POST with a body and GET with none where it
// names none, and of no method where the call does not say which.
func TestContracts_ARequestUrllibBuilds(t *testing.T) {
	for _, c := range []struct{ why, src, want string }{
		{"the method named", `req = urllib.request.Request(base + "/charge", data=body, method="POST")`, "consumes POST:/charge from base"},
		{"either quote, either case", "request.Request('/a', method='put')\nurllib.request.Request(f\"{HOST}/b/{n}\", headers={'k': 'v'}, method=\"Delete\")",
			"consumes PUT:/a, consumes DELETE:/b/{} from HOST"},
		{"a body and no method", "urllib.request.Request('https://billing.internal/charge', data=body)\nurllib.request.Request('/b', body)",
			"consumes POST:/charge from billing.internal, consumes POST:/b"},
		{"neither", "urllib.request.Request('/a')\nurllib.request.Request('/b', data=None, method=None)\nurllib.request.Request('/c', None, headers=h(x, y=1))",
			"consumes GET:/a, consumes GET:/b, consumes GET:/c"},
		{"over lines and comments", "urllib.request.Request(\n    base + '/charge',  # the charge, method='GET'\n    data=json.dumps({'a': [1, 2]}).encode(),\n    method='PATCH',  # not POST\n)",
			"consumes PATCH:/charge from base"},
		{"a method the call does not say", "urllib.request.Request('/a', method=verb)\nurllib.request.Request('/b', method='HEAD')\nurllib.request.Request('/c', **opts)\nurllib.request.Request('/d', method='PUT' if x else 'POST')\nurllib.request.Request('/e', data=b, method=", ""},
		{"another call of that name", "@request.Request('/a')\nRequest('/b', method='POST')\nrequests.Request('/c', method='POST')\nurllib.request.Request(x, '/d')", ""},
	} {
		var got []string
		for _, r := range contracts(c.src) {
			line := string(r.pred) + " " + r.name
			if r.base != "" {
				line += " from " + r.base
			}
			got = append(got, line)
		}
		if g := strings.Join(got, ", "); g != c.want {
			t.Errorf("%s: got %q, want %q", c.why, g, c.want)
		}
	}
}
