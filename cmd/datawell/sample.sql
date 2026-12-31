CREATE SCHEMA main.bike_shop COMMENT 'A made-up bike shop, to try things out (not finished)'
;
CREATE TABLE main.bike_shop.products (
  product_id INT COMMENT 'Number of the product',
  name STRING,
  category STRING COMMENT 'Bikes, Parts or Clothing',
  price DECIMAL(8, 2) COMMENT 'In euros'
) COMMENT 'What the shop sells'
;
INSERT INTO main.bike_shop.products VALUES
  (1, 'City bike', 'Bikes', 649.00),
  (2, 'Mountain bike', 'Bikes', 1199.00),
  (3, 'Cargo bike', 'Bikes', 3490.00),
  (4, 'Kids bike', 'Bikes', 289.00),
  (5, 'Tyre', 'Parts', 34.90),
  (6, 'Brake pads', 'Parts', 12.50),
  (7, 'Front light', 'Parts', 44.00),
  (8, 'Saddle', 'Parts', 59.00),
  (9, 'Helmet', 'Clothing', 79.00),
  (10, 'Rain jacket', 'Clothing', 119.00),
  (11, 'Gloves', 'Clothing', 24.90),
  (12, 'Lock', 'Parts', 69.00)
;
CREATE TABLE main.bike_shop.customers (
  customer_id INT COMMENT 'Number of the customer',
  name STRING COMMENT 'A made-up name',
  city STRING,
  joined DATE COMMENT 'When they first bought something'
) COMMENT 'People who bought something. None of them exist.'
;
INSERT INTO main.bike_shop.customers
SELECT
  CAST(id AS INT),
  concat(
    element_at(array('Ada', 'Ben', 'Chloe', 'Dov', 'Elif', 'Femi', 'Greta', 'Hiro', 'Ines', 'Jonas'), CAST(id % 10 + 1 AS INT)), ' ',
    element_at(array('Bello', 'Costa', 'Demir', 'Eriksen', 'Fischer', 'Garcia', 'Haddad', 'Ito', 'Jansen', 'Kowalski', 'Levi'), CAST(id * 7 % 11 + 1 AS INT))),
  element_at(array('Berlin', 'Lisbon', 'Lyon', 'Haifa', 'Oslo', 'Porto', 'Utrecht'), CAST(id * 3 % 7 + 1 AS INT)),
  date_add(DATE '2024-01-01', CAST(id * 37 % 700 AS INT))
FROM range(1, 201)
;
CREATE TABLE main.bike_shop.orders (
  order_id INT COMMENT 'Number of the order',
  customer_id INT COMMENT 'Who bought it, see customers',
  product_id INT COMMENT 'What they bought, see products',
  quantity INT,
  ordered_at TIMESTAMP,
  note STRING COMMENT 'What the customer wrote, if anything'
) COMMENT 'One row for each product in an order'
;
INSERT INTO main.bike_shop.orders
SELECT
  CAST(id AS INT),
  CAST(pmod(hash(id, 'customer'), 200) + 1 AS INT),
  CAST(pmod(hash(id, 'product'), 12) + 1 AS INT),
  CAST(pmod(hash(id, 'quantity'), 3) + 1 AS INT),
  timestamp_seconds(1767254400 + id * 6300 + pmod(hash(id, 'time'), 3600)),
  CASE WHEN id % 9 = 0 THEN element_at(array('Please call before delivery', 'It is a gift', 'Thank you!'), CAST(id DIV 9 % 3 + 1 AS INT)) END
FROM range(1, 5001)
;
