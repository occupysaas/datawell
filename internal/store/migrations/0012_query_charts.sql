-- How the page draws the result of a saved query: kind, x and y. Null if nobody chose it.
ALTER TABLE queries ADD COLUMN chart json;
