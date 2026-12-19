output "zone_id" {
  description = "Route53 hosted zone ID"
  value       = local.zone_id
}

output "name_servers" {
  description = "Hosted zone name servers"
  value       = var.create_zone ? aws_route53_zone.this[0].name_servers : []
}

output "record_fqdns" {
  description = "Created record FQDNs"
  value       = { for k, r in aws_route53_record.this : k => r.fqdn }
}
