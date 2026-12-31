ThisBuild / organization := "org.example.minispark"
ThisBuild / version := "0.3.0-SNAPSHOT"
ThisBuild / scalaVersion := "2.13.14"

lazy val root = (project in file("."))
  .settings(
    name := "mini-spark",
    Compile / unmanagedResourceDirectories += baseDirectory.value / "python"
  )
