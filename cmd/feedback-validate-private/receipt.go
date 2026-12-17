package main

// Public summaries contain fixed numeric fields, booleans and trusted caller
// ordinals. Private identity strings never appear in these types.
type rowInventory struct {
	Valid           int `json:"valid"`
	ContractFailure int `json:"contractFailure"`
}
type feedbackSizes struct {
	MaxNodeBytes      int  `json:"maxNodeBytes"`
	Over1280Count     int  `json:"over1280Count"`
	MaxListedRowBytes int  `json:"maxListedRowBytes"`
	Complete          bool `json:"complete"`
}
type structuralMatch struct {
	Checked              bool   `json:"checked"`
	Matches              bool   `json:"matches"`
	ForeignCustomerCount int    `json:"foreignCustomerCount"`
	DuplicateCount       int    `json:"duplicateCount"`
	RowHits              [9]int `json:"rowHits"`
}
