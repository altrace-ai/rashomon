package checktrail

import "fmt"

func ran(id, command, output string) Call {
	return Call{ID: id, Tool: "Bash", Command: command, Answered: true, Output: output}
}

func exited(id, command string, code int, output string) Call {
	c := ran(id, command, fmt.Sprintf("Exit code %d\n%s", code, output))
	c.Failed = true
	return c
}
