package providers

import (
	"context"
	"testing"

	tfjson "github.com/hashicorp/terraform-json"
)

// newS3Plan builds a plan mimicking the terraform-aws-modules/s3-bucket layout where
// every sub-resource references the bucket created in the same plan through
// `aws_s3_bucket.this[0].id`. Because that value is computed, terraform omits the
// `bucket` attribute from the sub-resource's planned values entirely.
func newS3Plan(subType string, after map[string]any) (*ProviderContext, map[string]any) {
	bucketRefs := []string{"aws_s3_bucket.this[0].id", "aws_s3_bucket.this[0]", "aws_s3_bucket.this"}
	plan := &tfjson.Plan{
		ResourceChanges: []*tfjson.ResourceChange{
			{
				Address: "aws_s3_bucket.this[0]",
				Type:    "aws_s3_bucket",
				Name:    "this",
				Index:   float64(0),
				Change:  &tfjson.Change{After: map[string]any{"bucket": "my-bucket"}},
			},
			{
				Address: subType + ".this[0]",
				Type:    subType,
				Name:    "this",
				Index:   float64(0),
				Change:  &tfjson.Change{After: after},
			},
		},
		Config: &tfjson.Config{
			RootModule: &tfjson.ConfigModule{
				Resources: []*tfjson.ConfigResource{
					{
						Address: "aws_s3_bucket.this",
						Type:    "aws_s3_bucket",
						Name:    "this",
						Expressions: map[string]*tfjson.Expression{
							"bucket": {ExpressionData: &tfjson.ExpressionData{ConstantValue: "my-bucket"}},
						},
					},
					{
						Address: subType + ".this",
						Type:    subType,
						Name:    "this",
						Expressions: map[string]*tfjson.Expression{
							"bucket": {ExpressionData: &tfjson.ExpressionData{References: bucketRefs}},
						},
					},
				},
			},
		},
	}

	ctx := NewProviderContext(context.Background(), plan)
	ctx.CurrentResource = plan.ResourceChanges[1]
	return ctx, after
}

func TestS3BucketSubResourcesWithComputedBucket(t *testing.T) {
	tests := []struct {
		resourceType string
		after        map[string]any
		want         string
	}{
		{"aws_s3_bucket_ownership_controls", map[string]any{}, "my-bucket"},
		{"aws_s3_bucket_public_access_block", map[string]any{"block_public_acls": true}, "my-bucket"},
		{"aws_s3_bucket_server_side_encryption_configuration", map[string]any{}, "my-bucket"},
		{"aws_s3_bucket_server_side_encryption_configuration", map[string]any{"expected_bucket_owner": "123456789012"}, "my-bucket,123456789012"},
		{"aws_s3_bucket_policy", map[string]any{"policy": "{}"}, "my-bucket"},
		{"aws_s3_bucket_versioning", map[string]any{}, "my-bucket"},
		{"aws_s3_bucket_acl", map[string]any{"acl": "private"}, "my-bucket,private"},
		{"aws_s3_bucket_acl", map[string]any{"expected_bucket_owner": "123456789012", "acl": "private"}, "my-bucket,123456789012,private"},
	}

	for _, tt := range tests {
		t.Run(tt.resourceType+"/"+tt.want, func(t *testing.T) {
			ctx, config := newS3Plan(tt.resourceType, tt.after)
			if got := GetImportID(ctx, tt.resourceType, config); got != tt.want {
				t.Fatalf("GetImportID(%s) = %q, want %q", tt.resourceType, got, tt.want)
			}
		})
	}
}

func TestS3BucketSubResourcesWithLiteralBucket(t *testing.T) {
	ctx := NewProviderContext(context.Background(), &tfjson.Plan{})
	config := map[string]any{"bucket": "literal-bucket"}
	for _, rt := range []string{
		"aws_s3_bucket_ownership_controls",
		"aws_s3_bucket_public_access_block",
		"aws_s3_bucket_server_side_encryption_configuration",
	} {
		if got := GetImportID(ctx, rt, config); got != "literal-bucket" {
			t.Fatalf("GetImportID(%s) = %q, want %q", rt, got, "literal-bucket")
		}
	}
}

// newModulePlan builds a plan mimicking a module instantiated with for_each per
// environment, where references in the module's configuration are relative to it.
func newModulePlan(envs ...string) *tfjson.Plan {
	refs := func(r ...string) *tfjson.Expression {
		return &tfjson.Expression{ExpressionData: &tfjson.ExpressionData{References: r}}
	}
	plan := &tfjson.Plan{
		Config: &tfjson.Config{
			RootModule: &tfjson.ConfigModule{
				ModuleCalls: map[string]*tfjson.ModuleCall{
					"lambda": {Module: &tfjson.ConfigModule{
						Resources: []*tfjson.ConfigResource{
							{Address: "aws_iam_policy.logging", Type: "aws_iam_policy", Name: "logging"},
							{Address: "aws_iam_policy.trigger", Type: "aws_iam_policy", Name: "trigger"},
							{Address: "aws_lambda_function.this", Type: "aws_lambda_function", Name: "this"},
							{
								Address: "aws_iam_role_policy_attachment.logs", Type: "aws_iam_role_policy_attachment", Name: "logs",
								Expressions: map[string]*tfjson.Expression{
									"policy_arn": refs("aws_iam_policy.logging.arn", "aws_iam_policy.logging"),
								},
							},
							{
								Address: "aws_iam_role_policy_attachment.trigger", Type: "aws_iam_role_policy_attachment", Name: "trigger",
								Expressions: map[string]*tfjson.Expression{
									"policy_arn": refs("aws_iam_policy.trigger[0].arn", "aws_iam_policy.trigger[0]", "aws_iam_policy.trigger"),
								},
							},
							{
								Address: "aws_lambda_event_source_mapping.this", Type: "aws_lambda_event_source_mapping", Name: "this",
								Expressions: map[string]*tfjson.Expression{
									"function_name": refs("aws_lambda_function.this.arn", "aws_lambda_function.this"),
								},
							},
						},
					}},
				},
			},
		},
	}

	for _, env := range envs {
		mod := `module.lambda["` + env + `"]`
		add := func(local, typ string, index any, after map[string]any) {
			plan.ResourceChanges = append(plan.ResourceChanges, &tfjson.ResourceChange{
				Address: mod + "." + local, ModuleAddress: mod, Type: typ, Index: index,
				Change: &tfjson.Change{After: after},
			})
		}
		add("aws_iam_policy.logging", "aws_iam_policy", nil, map[string]any{"name": env + "-logging", "path": "/lambda-policy/"})
		add("aws_iam_policy.trigger[0]", "aws_iam_policy", float64(0), map[string]any{"name": env + "-trigger", "path": "/"})
		add("aws_lambda_function.this", "aws_lambda_function", nil, map[string]any{"function_name": "gh-" + env})
		add("aws_iam_role_policy_attachment.logs", "aws_iam_role_policy_attachment", nil, map[string]any{"role": env + "-role"})
		add("aws_iam_role_policy_attachment.trigger[0]", "aws_iam_role_policy_attachment", float64(0), map[string]any{"role": env + "-role"})
		add("aws_lambda_event_source_mapping.this", "aws_lambda_event_source_mapping", nil, map[string]any{})
	}
	return plan
}

func TestResolveAttributeWithinModuleInstance(t *testing.T) {
	t.Setenv("AWS_ACCOUNT_ID", "123456789012")
	plan := newModulePlan("alpha", "qa")

	tests := []struct {
		address string
		attr    string
		want    string
	}{
		{`module.lambda["alpha"].aws_iam_role_policy_attachment.logs`, "policy_arn", "arn:aws:iam::123456789012:policy/lambda-policy/alpha-logging"},
		{`module.lambda["qa"].aws_iam_role_policy_attachment.logs`, "policy_arn", "arn:aws:iam::123456789012:policy/lambda-policy/qa-logging"},
		{`module.lambda["qa"].aws_iam_role_policy_attachment.trigger[0]`, "policy_arn", "arn:aws:iam::123456789012:policy/qa-trigger"},
		{`module.lambda["qa"].aws_lambda_event_source_mapping.this`, "function_name", "gh-qa"},
	}

	for _, tt := range tests {
		t.Run(tt.address, func(t *testing.T) {
			ctx := NewProviderContext(context.Background(), plan)
			for _, rc := range plan.ResourceChanges {
				if rc.Address == tt.address {
					ctx.CurrentResource = rc
				}
			}
			if ctx.CurrentResource == nil {
				t.Fatalf("resource %s not in plan", tt.address)
			}
			config := ctx.CurrentResource.Change.After.(map[string]any)
			if got := resolveAttribute(ctx, config, tt.attr); got != tt.want {
				t.Errorf("resolveAttribute(%s) = %q, want %q", tt.attr, got, tt.want)
			}
			if got := ctx.CurrentResource.Address; got != tt.address {
				t.Errorf("CurrentResource changed to %s", got)
			}
		})
	}
}

func TestS3ObjectImportID(t *testing.T) {
	config := map[string]any{"bucket": "my-bucket", "key": "env/app/payload.zip"}
	if got := GetImportID(nil, "aws_s3_object", config); got != "my-bucket/env/app/payload.zip" {
		t.Errorf("GetImportID(aws_s3_object) = %q", got)
	}
}
