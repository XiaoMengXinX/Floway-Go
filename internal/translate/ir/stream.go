package ir

import (
	"errors"
	"iter"
)

// Consume returns the records of a stream and a collector that has received
// each record by the time it is delivered. The sequence ends with an error if
// the stream is not well-formed. It can be iterated once.
//
// The source is read beyond the record that ends the stream, because anything
// after it is an error.
func Consume(source iter.Seq2[Record, error]) (*Collector, iter.Seq2[Record, error]) {
	collector := NewCollector()
	return collector, func(yield func(Record, error) bool) {
		started, ended := false, false
		for record, err := range source {
			if err == nil {
				err = checkSequence(record, started, ended)
			}
			if err == nil {
				_, err = collector.Apply(record)
			}
			if err != nil {
				yield(nil, err)
				return
			}
			switch record.(type) {
			case Start:
				started = true
			case Finish, Failure:
				ended = true
			}
			if !yield(record, nil) {
				return
			}
		}
		if !ended {
			yield(nil, errors.New("output IR stream ended without finish"))
		}
	}
}

func checkSequence(record Record, started, ended bool) error {
	if ended {
		return errors.New("output IR record arrived after finish")
	}
	switch record.(type) {
	case Start:
		if started {
			return errors.New("Duplicate output IR start")
		}
	case Finish:
		if !started {
			return errors.New("output IR finish arrived before start")
		}
	}
	return nil
}
