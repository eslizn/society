package commands

import (
	"context"

	"go.laravel.com/schedule"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("telegram:prune").Hourly()
	s.Command("telegram:schedules:dispatch").EveryMinute()
}
