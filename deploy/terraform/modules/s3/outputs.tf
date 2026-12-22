output "bucket_name" {
  description = "S3 bucket name"
  value       = aws_s3_bucket.this.bucket
}

output "bucket_arn" {
  description = "S3 bucket ARN"
  value       = aws_s3_bucket.this.arn
}

output "iam_role_arn" {
  description = "IRSA role ARN (null unless created)"
  value       = try(aws_iam_role.this[0].arn, null)
}
