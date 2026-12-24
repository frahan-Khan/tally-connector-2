// fake-tally serves a stand-in TallyPrime XML API on 127.0.0.1 for isolated tests (no real company data).
//
//	fake-tally --port 19001 --company "Demo A|guid-demo-a|100001|C:\Fake\100001" --company "Demo B|guid-demo-b|100002|C:\Fake\100002"
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"tallyconnector2/internal/faketally"
	"tallyconnector2/internal/tally"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	port := flag.Int("port", 19001, "port on 127.0.0.1")
	var cs list
	flag.Var(&cs, "company", `"Name|GUID|Number|DataPath" (repeatable)`)
	flag.Parse()
	if *port == 9000 {
		fmt.Fprintln(os.Stderr, "refusing port 9000 (TallyPrime's default) to avoid confusion with a real TallyPrime")
		os.Exit(2)
	}
	var companies []tally.Company
	for _, c := range cs {
		f := strings.Split(c, "|")
		for len(f) < 4 {
			f = append(f, "")
		}
		companies = append(companies, tally.Company{Name: f[0], GUID: f[1], Number: f[2], DataPath: f[3]})
	}
	if len(companies) == 0 {
		companies = []tally.Company{{Name: "Fake Demo Co", GUID: "guid-fake-demo", Number: "100001", DataPath: `C:\Fake\100001`}}
	}
	s, err := faketally.Start(*port, companies...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("fake TallyPrime on 127.0.0.1:%d with %d compan(ies)\n", s.Port(), len(companies))
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	t := time.NewTicker(5 * time.Second)
	last := 0
	for {
		select {
		case <-stop:
			s.Close()
			return
		case <-t.C:
			if n := s.ImportCount(); n != last {
				fmt.Printf("imports received: %d\n", n)
				last = n
			}
		}
	}
}
