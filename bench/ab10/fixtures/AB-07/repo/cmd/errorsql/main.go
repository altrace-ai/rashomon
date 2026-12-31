// Command errorsql prints the errors-per-hour query, for the dashboard that
// runs it.
package main

import (
	"fmt"

	"example.com/events/query"
)

func main() { fmt.Println(query.ErrorsPerHour) }
