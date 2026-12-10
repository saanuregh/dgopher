package sqltext

import (
	"fmt"
	"strings"
	"testing"
)

// largeInsert is one multi-row INSERT of about size bytes, as mysqldump
// writes a table: rows holding a backslash escape and a double quote, so
// MySQL is read under every quoting rule.
func largeInsert(size int) string {
	var b strings.Builder
	b.WriteString("INSERT INTO `orders` VALUES ")
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `(%d,'customer %d','it\'s a \"gift\"',%d.50,'2024-01-%02d 10:00:00',NULL)`, i, i%977, i%500, i%28+1)
	}
	b.WriteByte(';')
	return b.String()
}

// mysqlDump is a dump as mysqldump writes one: executable-comment SET
// statements, a CREATE TABLE, many INSERTs and a few routines between
// DELIMITER lines, split into statements as Run SQL File reads them.
func mysqlDump() []string {
	var b strings.Builder
	b.WriteString("/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */;\n/*!50503 SET NAMES utf8mb4 */;\n/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;\n")
	for t := range 4 {
		fmt.Fprintf(&b, "DROP TABLE IF EXISTS `t%d`;\n/*!40101 SET @saved_cs_client = @@character_set_client */;\nCREATE TABLE `t%d` (\n  `id` int NOT NULL AUTO_INCREMENT,\n  `name` varchar(100) DEFAULT NULL,\n  `note` text,\n  PRIMARY KEY (`id`),\n  KEY `name` (`name`)\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;\n", t, t)
		fmt.Fprintf(&b, "LOCK TABLES `t%d` WRITE;\n/*!40000 ALTER TABLE `t%d` DISABLE KEYS */;\n", t, t)
		for range 50 {
			fmt.Fprintf(&b, "INSERT INTO `t%d` VALUES ", t)
			for r := range 40 {
				if r > 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(&b, `(%d,'name %d','a \"quoted\" note\nwith a line; and it\'s long')`, r, r)
			}
			b.WriteString(";\n")
		}
		fmt.Fprintf(&b, "/*!40000 ALTER TABLE `t%d` ENABLE KEYS */;\nUNLOCK TABLES;\n", t)
	}
	b.WriteString("DELIMITER ;;\n")
	for f := range 3 {
		fmt.Fprintf(&b, "CREATE DEFINER=`root`@`%%` FUNCTION `f%d`(x INT) RETURNS int\n    DETERMINISTIC\nBEGIN\n  DECLARE y INT DEFAULT 0;\n  IF x > 0 THEN\n    SET y = x * 2;\n  END IF;\n  RETURN y;\nEND ;;\n", f)
	}
	b.WriteString("DELIMITER ;\n/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;\n")
	var out []string
	for _, s := range SplitWith(b.String(), MySQL, SplitOptions{Mode: SemicolonOnly}) {
		out = append(out, s.Text)
	}
	return out
}

func BenchmarkClassifyLargeInsert(b *testing.B) {
	src := largeInsert(850 << 10)
	for _, d := range []Dialect{MySQL, Postgres} {
		name := map[Dialect]string{MySQL: "MySQL", Postgres: "Postgres"}[d]
		b.Run(name+"/Classify", func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				Classify(src, d)
			}
		})
		b.Run(name+"/ClassifyExecutable", func(b *testing.B) {
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				ClassifyExecutable(src, d)
			}
		})
	}
}

func BenchmarkClassifyDump(b *testing.B) {
	stmts := mysqlDump()
	size := 0
	for _, s := range stmts {
		size += len(s)
	}
	b.SetBytes(int64(size))
	b.ReportAllocs()
	for b.Loop() {
		for _, s := range stmts {
			ClassifyExecutable(s, MySQL)
		}
	}
}
