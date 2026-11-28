package provider

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func slugValidator() validator.String {
	return stringvalidator.RegexMatches(slugPattern,
		"must be lowercase letters and digits separated by single hyphens, with no leading or trailing hyphen")
}
