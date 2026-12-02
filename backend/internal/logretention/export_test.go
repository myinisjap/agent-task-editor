package logretention

// SetArchivePageSize lets tests lower the log paging size; returns a restore func.
func SetArchivePageSize(n int64) func() {
	old := archivePageSize
	archivePageSize = n
	return func() { archivePageSize = old }
}

// SetBatchSize lets tests lower the run batch size; returns a restore func.
func SetBatchSize(n int64) func() {
	old := batchSize
	batchSize = n
	return func() { batchSize = old }
}
