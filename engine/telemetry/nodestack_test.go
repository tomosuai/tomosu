package telemetry

import "testing"

// The stack of the employee-list demo bug, as V8 prints it: the innermost
// frame first, library and Node-internal frames mixed in.
const nodeDemoStack = `TypeError: Cannot read properties of undefined (reading 'firstName')
    at fullName (/Users/dev/hrm/hrm_node_v2/lib/module/employee/employeeMapper.js:941:16)
    at /Users/dev/hrm/hrm_node_v2/lib/module/employee/employeeMapper.js:958:17
    at Array.map (<anonymous>)
    at newEmployeeListMapping (/Users/dev/hrm/hrm_node_v2/lib/module/employee/employeeMapper.js:955:31)
    at /Users/dev/hrm/hrm_node_v2/lib/module/employee/employeeFacade.js:640:29
    at process.processTicksAndRejections (node:internal/process/task_queues:105:5)
    at async Layer.handle [as handle_request] (/Users/dev/hrm/hrm_node_v2/node_modules/express/lib/router/layer.js:95:5)
`

// Frames come back innermost last (the order Python tracebacks have, which the
// linker walks from the end), without Node's own frames, installed packages or
// frames that have no file.
func TestParseStackReadsNodeStacks(t *testing.T) {
	got := ParseStack(nodeDemoStack)
	if len(got) != 4 {
		t.Fatalf("got %d frames, want 4: %+v", len(got), got)
	}
	last := got[len(got)-1]
	if last.Line != 941 || last.Function != "fullName" || last.File != "/Users/dev/hrm/hrm_node_v2/lib/module/employee/employeeMapper.js" {
		t.Errorf("the innermost frame must come last: %+v", last)
	}
	if got[0].Line != 640 || got[0].Function != "" {
		t.Errorf("the outermost frame comes first, an anonymous function has no name: %+v", got[0])
	}
	for _, f := range got {
		if f.File == "" || f.Line == 0 {
			t.Errorf("incomplete frame %+v", f)
		}
	}
}

func TestParseStackNodeVariants(t *testing.T) {
	cases := []struct {
		name, stack string
		file, fn    string
		line        int
	}{
		{"async", "Error: x\n    at async handler (/app/lib/a.js:10:5)", "/app/lib/a.js", "handler", 10},
		{"method with alias", "Error: x\n    at Service.run [as exec] (/app/lib/svc.js:7:9)", "/app/lib/svc.js", "run", 7},
		{"constructor", "Error: x\n    at new Repo (/app/lib/repo.js:3:11)", "/app/lib/repo.js", "Repo", 3},
		{"object literal", "Error: x\n    at Object.<anonymous> (/app/lib/b.js:1:1)", "/app/lib/b.js", "", 1},
		{"es module", "Error: x\n    at load (file:///app/lib/c.mjs:4:2)", "/app/lib/c.mjs", "load", 4},
		{"windows path", "Error: x\n    at load (C:\\app\\lib\\d.js:6:3)", "C:\\app\\lib\\d.js", "load", 6},
	}
	for _, tc := range cases {
		got := ParseStack(tc.stack)
		if len(got) != 1 || got[0].File != tc.file || got[0].Function != tc.fn || got[0].Line != tc.line {
			t.Errorf("%s: got %+v, want %s %q:%d", tc.name, got, tc.file, tc.fn, tc.line)
		}
	}
}

// Nothing that is not a stack yields frames, and Python tracebacks read as before.
func TestParseStackOtherText(t *testing.T) {
	for _, s := range []string{"", "something failed", "Error: x\n    at Array.map (<anonymous>)", "Error at line 4: bad"} {
		if got := ParseStack(s); len(got) != 0 {
			t.Errorf("%q gave frames %+v", s, got)
		}
	}
	py := "Traceback (most recent call last):\n  File \"/app/a.py\", line 5, in run\n    x()\n  File \"/app/b.py\", line 9, in x\n    y()\n"
	got := ParseStack(py)
	if len(got) != 2 || got[0].File != "/app/a.py" || got[1].Function != "x" {
		t.Errorf("python traceback: %+v", got)
	}
}
