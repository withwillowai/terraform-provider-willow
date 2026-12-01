# Import by the gateway ID from Admin Settings > Gateways or GET /api/admin/gateway.
# auth_secret is only returned on create, so it is null after import.
terraform import willow_gateway.prod gw_tun_AbCdEfGhIjKl
