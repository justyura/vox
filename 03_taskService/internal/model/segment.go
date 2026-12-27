package model

// Segment 表示原音频中的一个切片，时间范围包含相邻切片的重叠部分。
type Segment struct {
	Index   int
	StartMS int64
	EndMS   int64
}
