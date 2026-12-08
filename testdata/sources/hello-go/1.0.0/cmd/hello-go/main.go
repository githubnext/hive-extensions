// Command hello-go is a fixture: the smallest compiled extension program.
package main

import (
	"bufio"
	"fmt"
	"os"
)

func main() {
	s := bufio.NewScanner(os.Stdin)
	for s.Scan() {
		fmt.Println(`{"jsonrpc":"2.0","result":{}}`)
	}
}
