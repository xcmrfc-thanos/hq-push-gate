locals {
  zone_id = var.create_zone ? aws_route53_zone.this[0].zone_id : var.zone_id
}

resource "aws_route53_zone" "this" {
  count = var.create_zone ? 1 : 0

  name    = var.zone_name
  comment = "HQ Push Gate public zone (managed by Terraform)"

  tags = var.tags
}

resource "aws_route53_record" "this" {
  for_each = var.records

  zone_id = local.zone_id
  name    = each.value.name
  type    = each.value.type
  ttl     = each.value.ttl
  records = each.value.records

  lifecycle {
    precondition {
      condition     = var.create_zone || var.zone_id != ""
      error_message = "Either create_zone = true or zone_id must be provided for DNS records."
    }
  }
}
