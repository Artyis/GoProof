package main

import "sync"

type report struct {
	Functions  int      `json:"functions"`
	Annotated  int      `json:"annotated"`
	Verified   int      `json:"verified"`
	Failed     int      `json:"failed"`
	Unknown    int      `json:"unknown"`
	Properties int      `json:"properties"`
	Proved     int      `json:"provedProperties"`
	Percent    float64  `json:"percent"`
	Results    []result `json:"results"`
}

func coverage(rows []result) report {
	c := report{Results: rows}
	for _, r := range rows {
		if r.location != nil {
			c.Functions++
			if r.Status != "UNCOVERED" {
				c.Annotated++
			}
		}
		c.Properties += r.Properties
		switch r.Status {
		case "VERIFIED":
			c.Verified++
			c.Proved += r.Properties
		case "FAILED":
			c.Failed++
		case "UNKNOWN":
			c.Unknown++
		}
	}
	if c.Functions > 0 {
		c.Percent = 100 * float64(c.Verified) / float64(c.Functions)
	}
	return c
}

// Each task owns a distinct result slot. AST and dependency indexes are read only.
func parallel(tasks []func(), jobs int) {
	if jobs <= 1 {
		for _, task := range tasks {
			task()
		}
		return
	}
	var group sync.WaitGroup
	queue := make(chan func())
	for range min(jobs, len(tasks)) {
		group.Go(func() {
			for task := range queue {
				task()
			}
		})
	}
	for _, task := range tasks {
		queue <- task
	}
	close(queue)
	group.Wait()
}
