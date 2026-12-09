package usage

import (
	"math"
	"sort"
	"time"
)

const (
	hourMS = int64(time.Hour / time.Millisecond)
	dayMS  = int64(24 * time.Hour / time.Millisecond)
)

// Dashboard aggregates the index into the API-USG-001 payload. Scan and Now
// are left zero for the caller to fill.
func (s *Store) Dashboard(q Query, env EnvFunc) Payload {
	rows := s.rowsSnapshot()
	rangeName, envFilter, sourceFilter := normalizeQuery(q)
	loc := q.Loc
	if loc == nil {
		loc = time.Local
	}
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}

	var starts []int64
	var from, to, bucketMS int64
	if rangeName == RangeCustom {
		// normalizeQuery checked the days; a failure here fell back to 30d.
		first, last, _ := ParseDays(q.From, q.To, loc)
		starts, from, to, bucketMS = dayBuckets(first, last, loc)
	} else {
		starts, from, to, bucketMS = buckets(rangeName, now, loc)
	}
	series := make([]SeriesPoint, len(starts))
	for i := range series {
		series[i] = SeriesPoint{Start: starts[i], Sources: map[string]SeriesValue{}}
	}
	days := make([]dayAccumulator, len(starts))

	payload := Payload{
		Range:        rangeName,
		Env:          envFilter,
		Source:       sourceFilter,
		From:         from,
		To:           to,
		BucketMS:     bucketMS,
		Sources:      []SourceStat{},
		Environments: []EnvStat{},
		Series:       series,
		ByModel:      []ModelStat{},
		ByProject:    []ProjectStat{},
		ByDay:        []DayStat{},
	}

	var totals Totals
	var costByType CostByType
	firstBySource := map[string]int64{}
	sessions := map[[2]string]struct{}{}
	sources := map[string]*sourceAccumulator{}
	environments := map[string]*envAccumulator{}
	models := map[[2]string]*modelAccumulator{}
	projects := map[[2]string]*projectAccumulator{}

	for _, row := range rows {
		if first, ok := firstBySource[row.Source]; !ok || row.Hour < first {
			firstBySource[row.Source] = row.Hour
		}
		if row.Hour < from || row.Hour >= to {
			continue
		}
		if sourceFilter != "all" && row.Source != sourceFilter {
			continue
		}
		envName := EnvTerminal
		if env != nil {
			envName = env(row)
		}
		if envFilter != "all" && envName != envFilter {
			continue
		}

		tokens := row.Tokens()
		totals.CostUSD += row.CostUSD
		totals.Tokens += tokens
		totals.InputTokens += row.Input
		totals.CacheReadTokens += row.CacheRead
		totals.CacheWriteTokens += row.CacheWrite5m + row.CacheWrite1h
		totals.OutputTokens += row.Output
		totals.ReasoningTokens += row.Reasoning
		if row.Unpriced > 0 {
			totals.CostPartial = true
			totals.UnpricedTokens += row.Unpriced
		}
		if row.Fast {
			totals.FastCostUSD += row.CostUSD
		}
		sessions[[2]string{row.Source, row.Session}] = struct{}{}

		addCostByType(&costByType, row)

		if price, ok := PriceFor(row.Model, row.Fast); ok && row.Source != SourceOMP {
			totals.CacheSavingsUSD += float64(row.CacheRead) * (price.Input - price.CacheRead) / 1e6
		}

		bucket := bucketIndex(starts, row.Hour)
		if bucket >= 0 && bucket < len(series) {
			value := series[bucket].Sources[row.Source]
			value.CostUSD += row.CostUSD
			value.Tokens += tokens
			series[bucket].Sources[row.Source] = value

			days[bucket].costUSD += row.CostUSD
			days[bucket].tokens += tokens
			if days[bucket].sessions == nil {
				days[bucket].sessions = map[[2]string]struct{}{}
			}
			days[bucket].sessions[[2]string{row.Source, row.Session}] = struct{}{}
		}

		source := sources[row.Source]
		if source == nil {
			source = &sourceAccumulator{sessions: map[string]struct{}{}}
			sources[row.Source] = source
		}
		source.stat.Source = row.Source
		source.stat.CostUSD += row.CostUSD
		source.stat.Tokens += tokens
		source.stat.CachedTokens += row.CacheRead + row.CacheWrite5m + row.CacheWrite1h
		source.sessions[row.Session] = struct{}{}

		environment := environments[envName]
		if environment == nil {
			environment = &envAccumulator{sessions: map[[2]string]struct{}{}}
			environments[envName] = environment
		}
		environment.stat.Env = envName
		environment.stat.CostUSD += row.CostUSD
		environment.stat.Tokens += tokens
		environment.sessions[[2]string{row.Source, row.Session}] = struct{}{}

		modelKey := [2]string{row.Source, row.Model}
		model := models[modelKey]
		if model == nil {
			model = &modelAccumulator{sessions: map[[2]string]struct{}{}}
			models[modelKey] = model
		}
		model.stat.Model = row.Model
		model.stat.Source = row.Source
		model.stat.CostUSD += row.CostUSD
		model.stat.Tokens += tokens
		model.sessions[[2]string{row.Source, row.Session}] = struct{}{}

		projectKey := [2]string{row.Source, row.Project}
		project := projects[projectKey]
		if project == nil {
			project = &projectAccumulator{sessions: map[[2]string]struct{}{}}
			projects[projectKey] = project
		}
		project.stat.Project = row.Project
		project.stat.Source = row.Source
		project.stat.CostUSD += row.CostUSD
		project.stat.Tokens += tokens
		project.sessions[[2]string{row.Source, row.Session}] = struct{}{}
	}

	totals.Sessions = int64(len(sessions))
	payload.Totals = totals
	payload.CostByType = costByType

	for name, source := range sources {
		source.stat.Sessions = int64(len(source.sessions))
		source.stat.FirstAt = firstBySource[name]
		payload.Sources = append(payload.Sources, source.stat)
	}
	sort.Slice(payload.Sources, func(i, j int) bool {
		a, b := payload.Sources[i], payload.Sources[j]
		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		return a.Source < b.Source
	})

	for _, environment := range environments {
		environment.stat.Sessions = int64(len(environment.sessions))
		payload.Environments = append(payload.Environments, environment.stat)
	}
	sort.Slice(payload.Environments, func(i, j int) bool {
		a, b := payload.Environments[i], payload.Environments[j]
		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		return a.Env < b.Env
	})

	for _, model := range models {
		model.stat.Sessions = int64(len(model.sessions))
		payload.ByModel = append(payload.ByModel, model.stat)
	}
	sort.Slice(payload.ByModel, func(i, j int) bool {
		a, b := payload.ByModel[i], payload.ByModel[j]
		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Source < b.Source
	})
	if len(payload.ByModel) > 50 {
		payload.ByModel = payload.ByModel[:50]
	}

	for _, project := range projects {
		project.stat.Sessions = int64(len(project.sessions))
		payload.ByProject = append(payload.ByProject, project.stat)
	}
	sort.Slice(payload.ByProject, func(i, j int) bool {
		a, b := payload.ByProject[i], payload.ByProject[j]
		if a.CostUSD != b.CostUSD {
			return a.CostUSD > b.CostUSD
		}
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		return a.Source < b.Source
	})
	if len(payload.ByProject) > 50 {
		payload.ByProject = payload.ByProject[:50]
	}

	for i := len(days) - 1; i >= 0; i-- {
		payload.ByDay = append(payload.ByDay, DayStat{
			Start:    starts[i],
			CostUSD:  days[i].costUSD,
			Tokens:   days[i].tokens,
			Sessions: int64(len(days[i].sessions)),
		})
	}

	return payload
}

type sourceAccumulator struct {
	stat     SourceStat
	sessions map[string]struct{}
}

type envAccumulator struct {
	stat     EnvStat
	sessions map[[2]string]struct{}
}

type modelAccumulator struct {
	stat     ModelStat
	sessions map[[2]string]struct{}
}

type projectAccumulator struct {
	stat     ProjectStat
	sessions map[[2]string]struct{}
}

type dayAccumulator struct {
	costUSD  float64
	tokens   int64
	sessions map[[2]string]struct{}
}

// normalizeQuery applies the API-USG-001 defaults.
func normalizeQuery(q Query) (rangeName, env, source string) {
	rangeName = q.Range
	if !ValidRange(rangeName) {
		rangeName = "30d"
	}
	if rangeName == RangeCustom {
		if _, _, err := ParseDays(q.From, q.To, q.Loc); err != nil {
			rangeName = "30d"
		}
	}
	env = q.Env
	if env == "" {
		env = "all"
	}
	source = q.Source
	if source == "" {
		source = "all"
	}
	return rangeName, env, source
}

// buckets returns the start of every bucket, the window's From and To, and
// the bucket width.
func buckets(rangeName string, now time.Time, loc *time.Location) (starts []int64, from, to, bucketMS int64) {
	nowLocal := now.In(loc)
	if rangeName == "24h" {
		first := hourStart(nowLocal.Add(-24*time.Hour), loc)
		last := hourStart(nowLocal, loc)
		for at := first; !at.After(last); at = at.Add(time.Hour) {
			starts = append(starts, at.UnixMilli())
		}
		return starts, starts[0], last.Add(time.Hour).UnixMilli(), hourMS
	}

	days := 30
	switch rangeName {
	case "7d":
		days = 7
	case "90d":
		days = 90
	}
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	first := today.AddDate(0, 0, -days)
	for at := first; !at.After(today); at = at.AddDate(0, 0, 1) {
		starts = append(starts, at.UnixMilli())
	}
	return starts, starts[0], today.AddDate(0, 0, 1).UnixMilli(), dayMS
}

// dayBuckets returns the buckets of a custom range from the first to the last
// day, both included (REQ-USG-017): 24 hourly buckets for one day, one bucket
// per day otherwise.
func dayBuckets(first, last time.Time, loc *time.Location) (starts []int64, from, to, bucketMS int64) {
	first = time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
	last = time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, loc)
	end := last.AddDate(0, 0, 1)
	if first.Equal(last) {
		for at := first; at.Before(end); at = at.Add(time.Hour) {
			starts = append(starts, at.UnixMilli())
		}
		return starts, first.UnixMilli(), end.UnixMilli(), hourMS
	}
	for at := first; at.Before(end); at = at.AddDate(0, 0, 1) {
		starts = append(starts, at.UnixMilli())
	}
	return starts, first.UnixMilli(), end.UnixMilli(), dayMS
}

// hourStart is the local hour boundary containing t.
func hourStart(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
}

// bucketIndex is the bucket whose start is at or before hour.
func bucketIndex(starts []int64, hour int64) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > hour }) - 1
}

// addCostByType splits a row's cost by the kind of token it paid for. A row
// priced from the built-in table is split; a row whose cost came from the
// source's own record (OMP, Command Code costUsd) and a Lana or proxy router
// row with a given cost go to other.
func addCostByType(cost *CostByType, row Row) {
	split := row.Source == SourceClaude || row.Source == SourceAgy || row.Source == SourceDsh ||
		(row.Source == SourceCmd && !row.CostGiven) ||
		((row.Source == SourceLana || row.Source == SourceProxy) && row.Priced)
	if split {
		if price, ok := PriceFor(row.Model, row.Fast); ok {
			input := float64(row.Input) * price.Input / 1e6
			cacheRead := float64(row.CacheRead) * price.CacheRead / 1e6
			cacheWrite := (float64(row.CacheWrite5m)*price.CacheWrite5m + float64(row.CacheWrite1h)*price.CacheWrite1h) / 1e6
			output := float64(row.Output+row.Reasoning) * price.Output / 1e6
			cost.Input += input
			cost.CacheRead += cacheRead
			cost.CacheWrite += cacheWrite
			cost.Output += output
			other := row.CostUSD - (input + cacheRead + cacheWrite + output)
			if math.Abs(other) < 1e-12 {
				other = 0
			}
			cost.Other += other
			return
		}
	}
	cost.Other += row.CostUSD
}
