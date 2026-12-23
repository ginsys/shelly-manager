package provider

import (
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
)

// answers is a ReadInt that gives the answers in turn and counts the queries.
type answers struct {
	list  []answer
	asked int
}

type answer struct {
	value int
	found bool
	err   error
}

func (a *answers) read(string) (int, bool, error) {
	next := a.list[a.asked]
	a.asked++
	return next.value, next.found, next.err
}

func TestCheckServerStep(t *testing.T) {
	var noRow answer
	row := func(step int) answer { return answer{value: step, found: true} }
	noTable := answer{err: &mysql.MySQLError{Number: 1146}}
	for name, test := range map[string]struct {
		list    []answer
		refused string
		asked   int
	}{
		"a server that knows the step costs one query": {list: []answer{row(2)}, asked: 1},
		"a server that is too old":                     {list: []answer{row(3)}, refused: "newer version", asked: 1},
		"before the list step":                         {list: []answer{noTable}, asked: 1},
		"list step halfway, no record yet":             {list: []answer{noRow, {value: 0, found: true}}, asked: 2},
		"list step halfway, no step record at all":     {list: []answer{noRow, noTable}, asked: 2},
		"list step finished between the reads":         {list: []answer{noRow, {value: 1, found: true}, row(0)}, asked: 3},
		"list step finished, and a newer need":         {list: []answer{noRow, {value: 1, found: true}, row(3)}, refused: "newer version", asked: 3},
		"the row is lost":                              {list: []answer{noRow, {value: 1, found: true}, noRow}, refused: "lost the record", asked: 3},
		"the database fails":                           {list: []answer{{err: errors.New("no")}}, refused: "database connection failed", asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			reads := &answers{list: test.list}
			err := CheckServerStep(2, reads.read)
			if test.refused == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, test.refused)
			}
			assert.Equal(t, test.asked, reads.asked)
		})
	}
}
