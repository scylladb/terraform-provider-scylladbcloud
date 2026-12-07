package provider

import "errors"

// errNoMetadata is the error of a function that needs the deployment
// metadata when the provider configuration sets metadata to false.
var errNoMetadata = errors.New(`the provider did not load the deployment metadata: remove "metadata = false" from the provider configuration`)
