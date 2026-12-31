# Spark with what it needs to use Delta tables through Unity Catalog.
FROM docker.io/library/maven:3-eclipse-temurin-17@sha256:82f665df438fc87e2e50e7d04c347f3574125fceb384b7864942ecfffd3113d1 AS jars
WORKDIR /src
COPY pom.xml ./
# Spark brings its own Spark, Hadoop, Scala and logging files. javax.annotation-api
# is CDDL or GPL, and nothing needs it to run.
# The site with these files can't always be reached, so this tries a few times.
RUN for try in 1 2 3 4; do \
      mvn -B -ntp -q dependency:copy-dependencies -DincludeScope=runtime -DoutputDirectory=/jars \
        -DexcludeGroupIds=org.apache.spark,org.scala-lang,org.slf4j,org.apache.logging.log4j \
        -DexcludeArtifactIds=hadoop-client-api,hadoop-client-runtime,hadoop-common,javax.annotation-api && exit 0; \
      echo "Try $try failed"; sleep $((try * 15)); \
    done; exit 1

FROM docker.io/library/spark:4.3.0@sha256:69133d4a49a58b1e2738b24788ee885f6b9b6dd2388ff1b613ad1edde6a9b6d5 AS spark

# Where both have a library, only Spark's own version stays.
FROM spark AS extra
COPY --from=jars --chown=spark /jars/ /tmp/extra/
RUN name() { basename "$1" | sed -E 's/-[0-9][0-9.]*.*\.jar$//'; }; \
    for jar in /opt/spark/jars/*.jar; do name "$jar"; done | sort -u > /tmp/names; \
    for jar in /tmp/extra/*.jar; do if grep -qxF "$(name "$jar")" /tmp/names; then rm "$jar"; fi; done; \
    ls /tmp/extra

FROM spark
COPY --from=extra /tmp/extra/ /opt/spark/jars/
COPY spark-defaults.conf /opt/spark/conf/
ENV SPARK_NO_DAEMONIZE=1
EXPOSE 15002
CMD ["/opt/spark/sbin/start-connect-server.sh"]
