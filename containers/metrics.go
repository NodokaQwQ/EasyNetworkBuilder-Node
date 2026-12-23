package containers

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

type Metrics struct {
	CPU         *float64  `json:"cpu"`
	Memory      uint64    `json:"memory"`
	MemoryLimit uint64    `json:"memory_limit"`
	SampledAt   time.Time `json:"sampled_at"`
}

// Sampling is bounded, best-effort and independent of inventory success. Missing
// samples are unknown, never a fabricated zero. Disk is inspect's SizeRw only.
func (m *Manager) inventoryMetrics(ctx context.Context, rows []Container) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				b, err := m.api(ctx, "GET", "/containers/"+rows[i].ID+"/stats?stream=false", nil)
				if err != nil {
					continue
				}
				var s struct {
					CPU struct {
						Usage struct {
							Total uint64 `json:"total_usage"`
						} `json:"cpu_usage"`
						System uint64 `json:"system_cpu_usage"`
						Online uint64 `json:"online_cpus"`
					} `json:"cpu_stats"`
					Previous struct {
						Usage struct {
							Total uint64 `json:"total_usage"`
						} `json:"cpu_usage"`
						System uint64 `json:"system_cpu_usage"`
					} `json:"precpu_stats"`
					Memory struct {
						Usage uint64            `json:"usage"`
						Limit uint64            `json:"limit"`
						Stats map[string]uint64 `json:"stats"`
					} `json:"memory_stats"`
				}
				if json.Unmarshal(b, &s) != nil || s.Memory.Limit == 0 {
					continue
				}
				v := &Metrics{Memory: s.Memory.Usage, MemoryLimit: s.Memory.Limit, SampledAt: time.Now().UTC()}
				cache := s.Memory.Stats["inactive_file"]
				if cache == 0 {
					cache = s.Memory.Stats["total_inactive_file"]
				}
				if cache < v.Memory {
					v.Memory -= cache
				}
				if s.Previous.System > 0 && s.CPU.Online > 0 && s.CPU.System > s.Previous.System && s.CPU.Usage.Total >= s.Previous.Usage.Total {
					cpu := float64(s.CPU.Usage.Total-s.Previous.Usage.Total) / float64(s.CPU.System-s.Previous.System) * float64(s.CPU.Online) * 100
					v.CPU = &cpu
				}
				rows[i].Metrics = v
			}
		}()
	}
	for i := range rows {
		if i >= 100 || ctx.Err() != nil {
			break
		}
		if rows[i].State != "running" {
			continue
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
		}
	}
	close(jobs)
	workers.Wait()
}
