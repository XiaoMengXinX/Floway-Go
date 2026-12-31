package core

type UpstreamPluginDependencyUnavailableError struct{ ContributionType, ContributionID, Message string }

func (e *UpstreamPluginDependencyUnavailableError) Error() string { return e.Message }
func (*UpstreamPluginDependencyUnavailableError) ErrorName() string {
	return "UpstreamPluginDependencyUnavailableError"
}
