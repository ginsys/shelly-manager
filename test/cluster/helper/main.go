// Command helper runs in the cluster of the test in ../, as a pod of its own.
//
//	helper hold-sqlite <file>   keeps the write lock of a SQLite database until it is stopped
package main

import (
	"database/sql"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/glebarez/go-sqlite" // the server's own SQLite driver
)

func main() {
	if len(os.Args) != 3 || os.Args[1] != "hold-sqlite" {
		fmt.Fprintln(os.Stderr, "usage: helper hold-sqlite <file>")
		os.Exit(2)
	}
	if err := hold(os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// hold starts a transaction that takes the write lock at once. Readers are not stopped by it.
func hold(file string) error {
	stopped := make(chan os.Signal, 1)
	signal.Notify(stopped, syscall.SIGTERM, os.Interrupt)
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(60000)&_txlock=immediate")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	fmt.Println("holding")
	<-stopped
	return tx.Rollback()
}
