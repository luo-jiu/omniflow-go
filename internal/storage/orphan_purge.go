package storage

import (
	"context"
	"strings"
)

// OrphanPurger 以只读预演产生的版本摘要为条件删除精确对象键；调用方负责互斥同一键上的其他写入。
type OrphanPurger interface {
	InspectOrphanObject(context.Context, RecoveryObject) (string, error)
	PurgeInspectedOrphanObject(context.Context, RecoveryObject, string) (int, error)
}

// IsPurgeStampSubset 检查同一存储对象的现存版本是否为预演版本序列的子集，允许中断前已删除部分版本。
func IsPurgeStampSubset(actual, expected string) bool {
	now, was := strings.Split(actual, "."), strings.Split(expected, ".")
	if now[0] == "" || now[0] != was[0] {
		return false
	}
	next := 1
	for _, planned := range was[1:] {
		if next < len(now) && now[next] == planned {
			next++
		}
	}
	return next == len(now)
}
