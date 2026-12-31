-- The administration looks for the last message of each list of addresses.
CREATE INDEX notifications_through ON notifications USING gin (through);
