package main

import (
	"log"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
)

func main() {
	r := gin.Default()

	r.GET("/salud", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"servicio": "ms13", "estado": "ok"})
	})

	puerto := os.Getenv("PUERTO")
	if puerto == "" {
		puerto = "8080"
	}
	if err := r.Run(":" + puerto); err != nil {
		log.Fatal(err)
	}
}
