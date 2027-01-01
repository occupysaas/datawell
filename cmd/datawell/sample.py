# Databricks notebook source
# MAGIC %md
# MAGIC # Bike shop sales
# MAGIC This is an example with made-up data. Choose **Run all** to try it.
# MAGIC
# MAGIC - Cells run one after the other, and share their variables.
# MAGIC - Only you see what your cells show, until you save the notebook with results.
# MAGIC - To keep your own version, make a new notebook and copy the cells into it.

# COMMAND ----------

orders = spark.table("main.bike_shop.orders")
products = spark.table("main.bike_shop.products")
print(f"{orders.count()} orders of {products.count()} products")

# COMMAND ----------

# MAGIC %sql
# MAGIC SELECT category, sum(quantity * price) AS sales
# MAGIC FROM main.bike_shop.orders JOIN main.bike_shop.products USING (product_id)
# MAGIC GROUP BY category
# MAGIC ORDER BY sales DESC

# COMMAND ----------

# MAGIC %md
# MAGIC Python can go on with the result of the last SQL cell, which is in `_sqldf`.

# COMMAND ----------

best = _sqldf.first()
print(f"The best category is {best['category']}.")
