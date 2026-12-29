package bundletest

import (
	"embed"
	"fmt"
	"strings"

	"github.com/dufeut/scalars-db/internal/jsonx"
)

//go:embed apps
var apps embed.FS

// App is a real app of the owner's, "tickets", "expenses" or "inspections": its
// models as version 1 of a bundle, and its roles file.
func App(name string) (bundle, roles []byte) {
	read := func(file string) []byte {
		raw, err := apps.ReadFile("apps/" + name + "." + file + ".json")
		if err != nil {
			panic("bundletest: " + err.Error())
		}
		return raw
	}
	v, err := jsonx.Decode(read("models"))
	if err != nil {
		panic(fmt.Sprintf("bundletest: %s: %v", name, err))
	}
	var up, down []string
	step := func(there, back string) { up, down = append(up, there), append([]string{back}, down...) }
	file := v.(*jsonx.Object)
	for _, k := range file.Keys() {
		c, _ := file.Get(k)
		o := c.(*jsonx.Object)
		if k == "$db" {
			for _, s := range o.Keys() {
				to, _ := o.Get(s)
				const set = `{"kind":"set_db","target":{"level":"project"},"key":%q,%q:%q}`
				step(fmt.Sprintf(set, s, "to", to), fmt.Sprintf(set, s, "from", to))
			}
			continue
		}
		contents, err := jsonx.Marshal(o)
		if err != nil {
			panic(fmt.Sprintf("bundletest: %s: %v", name, err))
		}
		const domain = `{"kind":"%s_domain","name":%q,"contents":%s}`
		step(fmt.Sprintf(domain, "add", k, contents), fmt.Sprintf(domain, "remove", k, contents))
	}
	return Make(name, [2]string{"[" + strings.Join(up, ",") + "]", "[" + strings.Join(down, ",") + "]"}), read("roles")
}
