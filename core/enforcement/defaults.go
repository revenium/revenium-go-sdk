package enforcement

import "github.com/revenium/revenium-go-sdk/core"

// callDefaults are the organization, product, credential alias and job type
// a client puts on records that name none, so the cost-control check judges a
// call by the same attribution its record carries.
type callDefaults struct {
	organization    string
	product         string
	credentialAlias string
	jobType         string
}

func callDefaultsFor(rc *core.ReveniumConfig) callDefaults {
	defaults := core.RecordDefaults(rc)
	return callDefaults{
		organization:    stringOf(defaults["organizationName"]),
		product:         stringOf(defaults["productName"]),
		credentialAlias: stringOf(defaults["credentialAlias"]),
		jobType:         stringOf(defaults["agenticJobType"]),
	}
}

func (d callDefaults) complete(ec EvalContext) EvalContext {
	if core.IsBlank(ec.Organization) {
		ec.Organization = d.organization
	}
	if core.IsBlank(ec.ProductName) {
		ec.ProductName = d.product
	}
	if core.IsBlank(ec.JobType) && !ec.jobTypeFromAnswer {
		ec.JobType = d.jobType
	}
	return ec.withCredentialAlias(d.credentialAlias)
}

func stringOf(value interface{}) string {
	s, _ := value.(string)
	return s
}
