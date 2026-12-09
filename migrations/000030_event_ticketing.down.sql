DELETE FROM plan_entitlements WHERE feature_key = 'event_tickets';
DELETE FROM business_entitlements WHERE feature_key = 'event_tickets';
DELETE FROM features WHERE key = 'event_tickets';
DROP TABLE IF EXISTS tickets;
DROP TABLE IF EXISTS ticket_order_items;
DROP TABLE IF EXISTS ticket_orders;
DROP TABLE IF EXISTS event_ticket_types;
DROP TABLE IF EXISTS events;
ALTER TABLE business_payout_accounts DROP COLUMN IF EXISTS paystack_subaccount_code;
