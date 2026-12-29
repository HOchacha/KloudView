package main

import (
	"context"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
)

func main() {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, "postgres://kloudview:kloudview@127.0.0.1:55432/postgres?sslmode=disable")
	if err != nil {
		fmt.Println("connect:", err)
		os.Exit(1)
	}
	defer conn.Close(ctx)
	for _, statement := range os.Args[1:] {
		if _, err := conn.Exec(ctx, statement); err != nil {
			fmt.Println("exec:", statement, err)
			os.Exit(1)
		}
		fmt.Println("ok:", statement)
	}
}
