package incident

// Gap says that a collector was asked but could not answer. It is the
// opposite of an empty answer, which means "I looked and found nothing".
type Gap struct {
	Collector string `json:"collector"` // the name of the collector
	Reason    string `json:"reason"`    // why it could not answer
}
