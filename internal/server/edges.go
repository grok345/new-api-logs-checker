package server

import "github.com/grok345/new-api-logs-checker/internal/metrics"

func metricsFrtEdges() []int64  { return metrics.FrtEdgesMs }
func metricsUTEdges() []int64   { return metrics.UTEdgesSec }
func metricsFlowEdges() []int64 { return metrics.FlowEdges }

func metricsUserErrStatus() []int { return metrics.UserErrStatusOptions }
