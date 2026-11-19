// Compiled from the previous enhanced release, never from the code under test.
package main

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/model"
	"os"
)

func main() {
	common.IsMasterNode = true
	if p := os.Getenv("SQLITE_PATH"); p != "" {
		common.SQLitePath = p
	}
	must(model.InitDB())
	must(model.InitLogDB())
	m, err := linemanager.Open(model.DB)
	must(err)
	must(m.SaveTrace(linemanager.Trace{ID: "prior-extension-upgrade", CreatedAt: 1800000000, Alias: "legacy", Success: true, AttemptsCount: 2, Attempts: []linemanager.Attempt{{Number: 1, ChannelID: 1, Model: "ABC", Quality: "failure"}, {Number: 2, ChannelID: 2, Model: "abc", Success: true, Quality: "success"}}}))
	must(model.CloseDB())
	fmt.Println("Previous extension migration and legacy trace seeded")
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}
